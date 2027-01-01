// Package oneadmin serves the built admin and passes API calls and public media
// reads to their internal listeners.
package oneadmin

import (
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Config locates the admin files, internal API and site front door.
type Config struct {
	Root           string
	APIOrigin      string
	SiteOrigin     string
	TrustedProxies []*net.IPNet
}

const adminCSP = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https: http:; font-src 'self'; connect-src 'self'; form-action 'self'; frame-src https: http:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

// mediaAnswerTimeout is how long the site's front door may take to start an
// answer. The front door limits the download itself. A variable so that tests
// can shorten it.
var mediaAnswerTimeout = 30 * time.Second

// mediaDialTimeout is how long connecting to the site's front door may take.
const mediaDialTimeout = 5 * time.Second

// mediaFrontDoorDialer is the dialer of every media transport. Tests shorten
// its timeout.
var mediaFrontDoorDialer = &net.Dialer{Timeout: mediaDialTimeout}

// mediaRequestHeaders are all the front door needs to answer for a file. The
// session and headers that start other work there, such as a bot signature,
// stay out.
var mediaRequestHeaders = []string{"Accept", "If-Modified-Since", "If-None-Match"}

// NewHandler serves the admin single-page application from Config.Root.
func NewHandler(cfg Config) http.Handler {
	target, err := url.Parse(cfg.APIOrigin)
	if err != nil {
		target = &url.URL{Scheme: "http", Host: "127.0.0.1:8795"}
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			trusted := trustedPeer(r.In.RemoteAddr, cfg.TrustedProxies)
			r.SetURL(target)
			r.Out.Host = r.In.Host
			r.Out.Header.Del("X-Real-Ip")
			if trusted {
				r.Out.Header["X-Forwarded-For"] = r.In.Header["X-Forwarded-For"]
			}
			r.SetXForwarded()
			proto := ""
			if trusted {
				proto = r.In.Header.Get("X-Forwarded-Proto")
			}
			if proto == "" {
				proto = "http"
				if r.In.TLS != nil {
					proto = "https"
				}
			}
			r.Out.Header.Set("X-Forwarded-Proto", proto)
		},
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}
	siteTarget, err := url.Parse(cfg.SiteOrigin)
	if err != nil {
		siteTarget = &url.URL{}
	}
	mediaProxy := &httputil.ReverseProxy{
		Transport: &http.Transport{DialContext: mediaFrontDoorDialer.DialContext, ResponseHeaderTimeout: mediaAnswerTimeout, IdleConnTimeout: 90 * time.Second, DisableCompression: true},
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(siteTarget)
			r.Out.Body = http.NoBody
			r.Out.GetBody = nil
			r.Out.ContentLength = 0
			r.Out.TransferEncoding = nil
			r.Out.Trailer = nil
			r.Out.Header = http.Header{}
			for _, name := range mediaRequestHeaders {
				if values, ok := r.In.Header[name]; ok {
					r.Out.Header[name] = values
				}
			}
		},
		ModifyResponse: func(r *http.Response) error {
			r.Header.Del("Set-Cookie")
			r.Header.Del("Content-Security-Policy")
			r.Header.Del("X-Content-Type-Options")
			return nil
		},
		ErrorHandler: proxy.ErrorHandler,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w.Header())
		if ambiguousPath(r.URL) {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/media/") {
			if strings.Trim(strings.TrimPrefix(r.URL.Path, "/media/"), "/") == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.NotFound(w, r)
				return
			}
			mediaProxy.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			if !adminCalls(r) {
				http.NotFound(w, r)
				return
			}
			proxy.ServeHTTP(w, r)
			return
		}
		serveAdminFile(w, r, cfg.Root)
	})
}

// ambiguousPath reports a path the listener behind this one could resolve to
// another one than was checked here: it has a dot segment, plain or encoded, an
// encoded slash, or a control character. The front door drops tabs and line
// breaks before it resolves dots, so ".%09." is ".." there.
func ambiguousPath(u *url.URL) bool {
	if strings.ContainsFunc(u.Path, unicode.IsControl) {
		return true
	}
	if strings.Contains(strings.ToLower(u.RawPath), "%2f") {
		return true
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// adminCalls lists what the admin app asks the API for. This port is public and
// the API listener behind it is not, so nothing else goes through.
func adminCalls(r *http.Request) bool {
	switch p := r.URL.Path; {
	case p == "/api/v1/admin", strings.HasPrefix(p, "/api/v1/admin/"):
		return true
	case p == "/api/public/v1/settings":
		return r.Method == http.MethodGet
	default:
		return false
	}
}

func serveAdminFile(w http.ResponseWriter, r *http.Request, root string) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if !filepath.IsLocal(name) {
		http.NotFound(w, r)
		return
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = rootDir.Close() }()
	info, err := rootDir.Stat(name)
	if err == nil && !info.IsDir() {
		cacheHeader(w, name)
		serveRootFile(w, r, rootDir, name)
		return
	}
	if path.Ext(name) != "" {
		http.NotFound(w, r)
		return
	}
	if _, err := rootDir.Stat("index.html"); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	serveRootFile(w, r, rootDir, "index.html")
}

func serveRootFile(w http.ResponseWriter, r *http.Request, root *os.Root, name string) {
	file, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, name, info.ModTime(), file)
}

var hashedAssetName = regexp.MustCompile(`[-_][A-Za-z0-9_-]{8,}\.[^/]+$`)

func cacheHeader(w http.ResponseWriter, file string) {
	base := path.Base(file)
	if base == "index.html" {
		w.Header().Set("Cache-Control", "no-store")
		return
	}
	if hashedAssetName.MatchString(base) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
}

func securityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", adminCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
}

func trustedPeer(remoteAddr string, trusted []*net.IPNet) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, network := range trusted {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

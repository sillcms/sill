// Package oneadmin serves the built admin and passes API calls to the API.
package oneadmin

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Config locates the admin files and the internal API.
type Config struct {
	Root      string
	APIOrigin string
}

const adminCSP = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https: http:; font-src 'self'; connect-src 'self'; form-action 'self'; frame-src https: http:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

// NewHandler serves the admin single-page application from Config.Root.
func NewHandler(cfg Config) http.Handler {
	target, err := url.Parse(cfg.APIOrigin)
	if err != nil {
		target = &url.URL{Scheme: "http", Host: "127.0.0.1:8795"}
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	director := proxy.Director
	proxy.Director = func(r *http.Request) {
		host := r.Host
		r.Header.Del("Forwarded")
		r.Header.Del("X-Forwarded-For")
		r.Header.Del("X-Real-Ip")
		proto := r.Header.Get("X-Forwarded-Proto")
		if proto == "" {
			proto = "http"
			if r.TLS != nil {
				proto = "https"
			}
		}
		director(r)
		r.Host = host
		r.Header.Set("X-Forwarded-Proto", proto)
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w.Header())
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			proxy.ServeHTTP(w, r)
			return
		}
		serveAdminFile(w, r, cfg.Root)
	})
}

func serveAdminFile(w http.ResponseWriter, r *http.Request, root string) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	full := filepath.Join(root, name)
	info, err := os.Stat(full)
	if err == nil && !info.IsDir() {
		cacheHeader(w, full)
		http.ServeFile(w, r, full)
		return
	}
	if path.Ext(name) != "" {
		http.NotFound(w, r)
		return
	}
	index := filepath.Join(root, "index.html")
	if _, err := os.Stat(index); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, index)
}

var hashedAssetName = regexp.MustCompile(`[-_][A-Za-z0-9_-]{8,}\.[^/]+$`)

func cacheHeader(w http.ResponseWriter, file string) {
	base := filepath.Base(file)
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

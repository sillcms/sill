package botauth

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const signatureLabel = "sig1"

// Signer signs outgoing requests with the Web Bot Auth profile.
type Signer struct {
	key          *Key
	directoryURL string
	now          func() time.Time
}

// NewSigner returns a signer that names the site's key directory in Signature-Agent.
func NewSigner(key *Key, siteURL string) (*Signer, error) {
	if key == nil {
		return nil, errors.New("botauth: signing key is not configured")
	}
	directoryURL, err := siteDirectoryURL(siteURL)
	if err != nil {
		return nil, err
	}
	return &Signer{key: key, directoryURL: directoryURL, now: time.Now}, nil
}

func siteDirectoryURL(siteURL string) (string, error) {
	u, err := url.Parse(siteURL)
	if err != nil || u.Scheme == "" || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("SITE_URL must be an absolute http(s) origin when CMS_SIGNING_KEY is set")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("SITE_URL must be an origin without userinfo, path, query or fragment")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = DirectoryPath
	return u.String(), nil
}

// DirectoryURL returns the key directory URL this signer advertises.
func (s *Signer) DirectoryURL() string {
	return s.directoryURL
}

// SignRequest adds Signature-Agent, Signature-Input and Signature to req.
func (s *Signer) SignRequest(req *http.Request) {
	s.signRequestAt(req, s.now())
}

func (s *Signer) signRequestAt(req *http.Request, created time.Time) {
	createdUnix := created.Unix()
	expiresUnix := created.Add(5 * time.Minute).Unix()
	agent := signatureLabel + "=" + strconv.Quote(s.directoryURL)
	req.Header.Set("Signature-Agent", agent)
	agentComponent := `"signature-agent";key="` + signatureLabel + `"`
	params := fmt.Sprintf(`("@authority" "signature-agent";key="%s");created=%d;expires=%d;keyid="%s";alg="ed25519";tag="web-bot-auth"`,
		signatureLabel, createdUnix, expiresUnix, s.key.kid)
	base := "\"@authority\": " + requestAuthority(req) + "\n" +
		agentComponent + ": " + strconv.Quote(s.directoryURL) + "\n" +
		`"@signature-params": ` + params
	signature := ed25519.Sign(s.key.private, []byte(base))
	req.Header.Set("Signature-Input", signatureLabel+"="+params)
	req.Header.Set("Signature", signatureLabel+"=:"+base64.StdEncoding.EncodeToString(signature)+":")
}

func componentValue(req *http.Request, name string) (string, error) {
	switch name {
	case "@authority":
		return requestAuthority(req), nil
	case "@method":
		return req.Method, nil
	case "@scheme":
		return req.URL.Scheme, nil
	case "@path":
		if req.URL.Path == "" {
			return "/", nil
		}
		return req.URL.EscapedPath(), nil
	case "@target-uri":
		return req.URL.String(), nil
	case "@request-target":
		target := req.URL.EscapedPath()
		if target == "" {
			target = "/"
		}
		if req.URL.RawQuery != "" {
			target += "?" + req.URL.RawQuery
		}
		return target, nil
	}
	if strings.HasPrefix(name, "@") {
		return "", errors.New("unsupported derived component")
	}
	values := req.Header.Values(name)
	if len(values) == 0 {
		return "", errors.New("covered header is missing")
	}
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
	}
	return strings.Join(values, ", "), nil
}

func requestAuthority(req *http.Request) string {
	hostport := req.Host
	if hostport == "" && req.URL != nil {
		hostport = req.URL.Host
	}
	u, err := url.Parse("//" + hostport)
	if err != nil {
		return strings.ToLower(hostport)
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port == "" || defaultPort(req.URL.Scheme, port) {
		return host
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), port)
}

func defaultPort(scheme, port string) bool {
	return scheme == "http" && port == "80" || scheme == "https" && port == "443"
}

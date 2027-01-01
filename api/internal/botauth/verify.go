package botauth

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	directoryCacheTTL = time.Hour
	maxDirectories    = 100
	maxDirectoryBytes = 1 << 20
	// Verification runs on the visitor's request, so a slow or failing directory
	// must not be fetched again and again, nor by many requests at once.
	directoryFailureTTL = 5 * time.Minute
	maxDirectoryFetches = 4
	// A visitor picks the agent host, so one client could otherwise spend every
	// fetch on hosts it controls and keep known agents' directories out of cache.
	clientFetchBudget = 5
	clientFetchWindow = 10 * time.Minute
	maxFetchClients   = 1000
	// Each request verifies against at most one key, and a visitor chooses the
	// directory, so neither the directory size nor the signature lifetime may be
	// left to the remote side.
	maxDirectoryKeys   = 16
	maxSignatureWindow = 5 * time.Minute
)

var (
	errDirectoryBusy    = errors.New("agent directory fetches are at capacity")
	errClientOverBudget = errors.New("client has used its agent directory fetch budget")
)

// ErrBadSignature means the request's signature material was malformed, outside
// its time window, or not signed by the key it named.
var ErrBadSignature = errors.New("web bot signature is invalid")

type directoryCacheEntry struct {
	url       string
	keys      []directoryJWK
	expiresAt time.Time
	storedAt  time.Time
}

// Verifier checks incoming Web Bot Auth signatures and caches agent key directories.
type Verifier struct {
	client *http.Client
	now    func() time.Time

	mu          sync.Mutex
	directories map[string]directoryCacheEntry
	failures    map[string]time.Time
	badLogged   map[string]time.Time
	goodLogged  map[string]time.Time
	clients     map[string]clientFetches
	fetchSlots  chan struct{}
}

type clientFetches struct {
	windowStart time.Time
	count       int
}

// NewVerifier returns a verifier. A nil client uses an HTTPS-only transport
// that does not follow redirects and refuses non-public dial addresses.
func NewVerifier(client *http.Client) *Verifier {
	if client == nil {
		client = publicDirectoryClient(10 * time.Second)
	}
	return &Verifier{
		client:      client,
		now:         time.Now,
		directories: make(map[string]directoryCacheEntry),
		failures:    make(map[string]time.Time),
		badLogged:   make(map[string]time.Time),
		goodLogged:  make(map[string]time.Time),
		clients:     make(map[string]clientFetches),
		fetchSlots:  make(chan struct{}, maxDirectoryFetches),
	}
}

func publicDirectoryClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout: timeout,
		Control: publicAddressControl,
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:         dialer.DialContext,
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 5 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func publicAddressControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if i := strings.LastIndex(host, "%"); i >= 0 {
		host = host[:i]
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if !IsPublicAddr(ip) {
		return errors.New("host resolves to a non-public address")
	}
	return nil
}

// IsPublicAddr reports whether ip is a globally routable unicast address,
// treating an IPv4-mapped IPv6 address as the IPv4 address it carries.
func IsPublicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() ||
		(ip.Is6() && !globalUnicast6.Contains(ip)) {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// The netip predicates miss these special-purpose ranges. Shared (CGNAT) space
// can hold a host's own peers, and the IPv6 translation prefixes can reach
// private IPv4 through a NAT64 or relay.
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), // Azure's host services
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3fff::/20"),
}

// IANA allocates global unicast IPv6 only from 2000::/3; anything else, such as
// the 5f00::/16 SRv6 SID block, is special-purpose.
var globalUnicast6 = netip.MustParsePrefix("2000::/3")

// VerifyRequest verifies a request carrying Signature, Signature-Input and
// Signature-Agent. It returns nil without doing work when any header is absent.
// req.RemoteAddr identifies the client for the directory fetch budget.
func (v *Verifier) VerifyRequest(ctx context.Context, req *http.Request) error {
	_, err := v.Verify(ctx, req)
	return err
}

// Bot names a bot whose signature verified: the key id it signed with and the
// host of the key directory it declared in Signature-Agent.
type Bot struct {
	KeyID string
	Agent string
}

// Verify is VerifyRequest that also returns the verified bot. The Bot is the
// zero value when the request carries no signature headers or verification fails.
func (v *Verifier) Verify(ctx context.Context, req *http.Request) (Bot, error) {
	if req.Header.Get("Signature") == "" || req.Header.Get("Signature-Input") == "" || req.Header.Get("Signature-Agent") == "" {
		return Bot{}, nil
	}
	inputs, err := parseSignatureInput(req.Header.Get("Signature-Input"))
	if err != nil {
		return Bot{}, ErrBadSignature
	}
	signatures, err := parseSignatureHeader(req.Header.Get("Signature"))
	if err != nil {
		return Bot{}, ErrBadSignature
	}
	// Only the first eligible signature is checked, so one request costs at most one
	// directory lookup however many signatures it carries.
	now := v.now()
	for _, input := range inputs {
		signature, ok := signatures[input.label]
		if !ok || !validSignatureMetadata(input, now) {
			continue
		}
		member, ok := coveredAgentMember(input)
		if !ok {
			continue
		}
		// The key directory is the Signature-Agent member this signature covers, so a
		// signature cannot be checked against keys from a member it did not sign.
		agentURL, err := signatureAgentURL(req.Header.Get("Signature-Agent"), member)
		if err != nil {
			return Bot{}, ErrBadSignature
		}
		keys, err := v.directoryKeys(ctx, clientKey(req.RemoteAddr), agentURL)
		if err != nil {
			return Bot{}, err
		}
		host := directoryHost(agentURL)
		if !verifySignature(req, input, signature, keys) {
			v.logBadSignature(host)
			return Bot{}, ErrBadSignature
		}
		if v.firstLogThisHour(v.goodLogged, host) {
			slog.Info("verified web bot signature", "agent_host", host)
		}
		keyID, _ := inputParam(input.params, "keyid", "string")
		return Bot{KeyID: keyID, Agent: host}, nil
	}
	return Bot{}, ErrBadSignature
}

func clientKey(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}

func directoryHost(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Host
}

func (v *Verifier) logBadSignature(host string) {
	if v.firstLogThisHour(v.badLogged, host) {
		slog.Warn("web bot signature rejected", "agent_host", host)
	}
}

// firstLogThisHour reports whether host has not been logged in logged within the
// last hour, and records it. Verification runs on every request, so per-request
// log lines would let any signed client flood the logs.
func (v *Verifier) firstLogThisHour(logged map[string]time.Time, host string) bool {
	if host == "" {
		return false
	}
	now := v.now()
	v.mu.Lock()
	defer v.mu.Unlock()
	if last, ok := logged[host]; ok && now.Sub(last) < time.Hour {
		return false
	}
	if len(logged) >= maxDirectories {
		oldestKey := ""
		var oldest time.Time
		for key, at := range logged {
			if oldestKey == "" || at.Before(oldest) {
				oldestKey, oldest = key, at
			}
		}
		delete(logged, oldestKey)
	}
	logged[host] = now
	return true
}

// Directories and failures are cached per agent host, so a visitor rotating
// paths on one host gets one fetch, not one per path. A host serves a single
// directory at a time: another path on a cached host is refused until the entry
// expires rather than fetched over it.
func (v *Verifier) directoryKeys(ctx context.Context, client, rawURL string) ([]directoryJWK, error) {
	host := directoryHost(rawURL)
	now := v.now()
	v.mu.Lock()
	if entry, ok := v.directories[host]; ok && now.Before(entry.expiresAt) {
		v.mu.Unlock()
		if entry.url != rawURL {
			return nil, errors.New("agent host has a different directory cached")
		}
		return append([]directoryJWK(nil), entry.keys...), nil
	}
	if failedAt, ok := v.failures[host]; ok && now.Sub(failedAt) < directoryFailureTTL {
		v.mu.Unlock()
		return nil, errors.New("agent directory failed recently")
	}
	v.mu.Unlock()

	select {
	case v.fetchSlots <- struct{}{}:
		defer func() { <-v.fetchSlots }()
	default:
		return nil, errDirectoryBusy
	}
	if !v.spendClientFetch(client, now) {
		return nil, errClientOverBudget
	}
	keys, err := v.fetchDirectory(ctx, rawURL)
	if err != nil {
		v.recordFailure(host)
		return nil, err
	}
	v.storeDirectory(host, rawURL, keys)
	return keys, nil
}

// spendClientFetch records one directory fetch for client, or reports false when
// the client has used its budget for the current window. When every tracked
// client is inside its window, unknown clients are refused rather than evicting
// one, so many addresses cannot reset each other's budgets.
func (v *Verifier) spendClientFetch(client string, now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	budget, ok := v.clients[client]
	if !ok || now.Sub(budget.windowStart) >= clientFetchWindow {
		if !ok && len(v.clients) >= maxFetchClients {
			for key, b := range v.clients {
				if now.Sub(b.windowStart) >= clientFetchWindow {
					delete(v.clients, key)
				}
			}
			if len(v.clients) >= maxFetchClients {
				return false
			}
		}
		budget = clientFetches{windowStart: now}
	}
	if budget.count >= clientFetchBudget {
		return false
	}
	budget.count++
	v.clients[client] = budget
	return true
}

func (v *Verifier) recordFailure(host string) {
	now := v.now()
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.failures) >= maxDirectories {
		for key, at := range v.failures {
			if now.Sub(at) >= directoryFailureTTL {
				delete(v.failures, key)
			}
		}
	}
	if _, exists := v.failures[host]; !exists && len(v.failures) >= maxDirectories {
		oldestKey := ""
		var oldest time.Time
		for key, at := range v.failures {
			if oldestKey == "" || at.Before(oldest) {
				oldestKey, oldest = key, at
			}
		}
		delete(v.failures, oldestKey)
	}
	v.failures[host] = now
}

func (v *Verifier) fetchDirectory(ctx context.Context, rawURL string) ([]directoryJWK, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", DirectoryContentType)
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent directory fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("agent directory returned %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDirectoryBytes+1))
	if err != nil {
		return nil, fmt.Errorf("agent directory read: %w", err)
	}
	if len(body) > maxDirectoryBytes {
		return nil, errors.New("agent directory exceeds 1 MiB")
	}
	var document struct {
		Keys []directoryJWK `json:"keys"`
	}
	if err := json.Unmarshal(body, &document); err != nil {
		return nil, errors.New("agent directory is not valid JSON")
	}
	keys := make([]directoryJWK, 0, maxDirectoryKeys)
	seen := make(map[string]bool, maxDirectoryKeys)
	for _, key := range document.Keys {
		if len(keys) == maxDirectoryKeys {
			break
		}
		if _, ok := jwkPublicKey(key); ok && key.Kid != "" && !seen[key.Kid] {
			seen[key.Kid] = true
			keys = append(keys, key)
		}
	}
	return keys, nil
}

func (v *Verifier) storeDirectory(host, rawURL string, keys []directoryJWK) {
	storedAt := v.now()
	v.mu.Lock()
	for key, entry := range v.directories {
		if !storedAt.Before(entry.expiresAt) {
			delete(v.directories, key)
		}
	}
	if _, exists := v.directories[host]; !exists && len(v.directories) >= maxDirectories {
		oldestKey := ""
		var oldest time.Time
		for key, entry := range v.directories {
			if oldestKey == "" || entry.storedAt.Before(oldest) {
				oldestKey, oldest = key, entry.storedAt
			}
		}
		delete(v.directories, oldestKey)
	}
	v.directories[host] = directoryCacheEntry{url: rawURL, keys: append([]directoryJWK(nil), keys...), expiresAt: storedAt.Add(directoryCacheTTL), storedAt: storedAt}
	delete(v.failures, host)
	v.mu.Unlock()
}

func jwkPublicKey(key directoryJWK) (ed25519.PublicKey, bool) {
	if key.Kty != "OKP" || key.Crv != "Ed25519" {
		return nil, false
	}
	public, err := base64.RawURLEncoding.DecodeString(key.X)
	if err != nil {
		public, err = base64.URLEncoding.DecodeString(key.X)
	}
	if err != nil || len(public) != ed25519.PublicKeySize {
		return nil, false
	}
	return ed25519.PublicKey(public), true
}

func verifySignature(req *http.Request, input signatureInput, signature []byte, keys []directoryJWK) bool {
	base, err := verificationBase(req, input)
	if err != nil {
		return false
	}
	keyID, _ := inputParam(input.params, "keyid", "string")
	for _, jwk := range keys {
		if jwk.Kid != keyID {
			continue
		}
		public, ok := jwkPublicKey(jwk)
		return ok && ed25519.Verify(public, []byte(base), signature)
	}
	return false
}

// coveredAgentMember returns the Signature-Agent dictionary member the signature
// covers, or "" when it covers the whole header.
func coveredAgentMember(input signatureInput) (string, bool) {
	authority, agent, member := false, false, ""
	for _, component := range input.components {
		if component.name == "@authority" && len(component.params) == 0 {
			authority = true
		}
		if component.name != "signature-agent" {
			continue
		}
		if len(component.params) == 0 {
			agent, member = true, ""
		}
		if len(component.params) == 1 && component.params[0].key == "key" && component.params[0].value.kind == "string" && component.params[0].value.text == input.label {
			agent, member = true, input.label
		}
	}
	return member, authority && agent
}

func validSignatureMetadata(input signatureInput, now time.Time) bool {
	createdText, ok := inputParam(input.params, "created", "integer")
	if !ok {
		return false
	}
	expiresText, ok := inputParam(input.params, "expires", "integer")
	if !ok {
		return false
	}
	keyID, ok := inputParam(input.params, "keyid", "string")
	if !ok || keyID == "" {
		return false
	}
	alg, ok := inputParam(input.params, "alg", "string")
	if !ok || alg != "ed25519" {
		return false
	}
	tag, ok := inputParam(input.params, "tag", "string")
	if !ok || tag != "web-bot-auth" {
		return false
	}
	created, err := strconv.ParseInt(createdText, 10, 64)
	if err != nil {
		return false
	}
	expires, err := strconv.ParseInt(expiresText, 10, 64)
	// A negative created would let expires-created overflow past the window check.
	if err != nil || created < 0 || expires <= created || expires-created > int64(maxSignatureWindow/time.Second) {
		return false
	}
	nowUnix := now.Unix()
	return created <= nowUnix && nowUnix < expires
}

// RFC 9421 types each parameter, so a quoted "1765000000" is not a valid created.
func inputParam(params []signatureParam, name, kind string) (string, bool) {
	for _, param := range params {
		if param.key == name {
			return param.value.text, param.value.kind == kind
		}
	}
	return "", false
}

func verificationBase(req *http.Request, input signatureInput) (string, error) {
	lines := make([]string, 0, len(input.components)+1)
	covered := make([]string, 0, len(input.components))
	seen := make(map[string]bool, len(input.components))
	for _, component := range input.components {
		identifier := componentIdentifier(component)
		if seen[identifier] {
			return "", ErrBadSignature
		}
		seen[identifier] = true
		value, err := verificationComponentValue(req, component)
		if err != nil {
			return "", ErrBadSignature
		}
		covered = append(covered, identifier)
		lines = append(lines, identifier+": "+value)
	}
	lines = append(lines, `"@signature-params": (`+strings.Join(covered, " ")+")"+serializeSignatureParams(input.params))
	return strings.Join(lines, "\n"), nil
}

func structuredString(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return `"` + value + `"`
}

func componentIdentifier(component signatureComponent) string {
	return structuredString(component.name) + serializeSignatureParams(component.params)
}

func verificationComponentValue(req *http.Request, component signatureComponent) (string, error) {
	if len(component.params) == 0 {
		return componentValue(req, component.name)
	}
	if strings.HasPrefix(component.name, "@") || len(component.params) != 1 || component.params[0].key != "key" || component.params[0].value.kind != "string" {
		return "", ErrBadSignature
	}
	values := req.Header.Values(component.name)
	if len(values) == 0 {
		return "", ErrBadSignature
	}
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
	}
	return dictionaryMemberValue(strings.Join(values, ", "), component.params[0].value.text)
}

func dictionaryMemberValue(header, key string) (string, error) {
	found := false
	value := ""
	for _, entry := range splitTopLevel(header, ',') {
		name, rest, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || strings.TrimSpace(name) != key {
			continue
		}
		if found {
			return "", ErrBadSignature
		}
		found = true
		p := &structuredParser{input: strings.TrimSpace(rest)}
		item, err := p.item()
		if err != nil {
			return "", ErrBadSignature
		}
		params, err := p.params()
		p.skipSpaces()
		if err != nil || !p.eof() {
			return "", ErrBadSignature
		}
		value = serializeStructuredItem(item) + serializeSignatureParams(params)
	}
	if !found {
		return "", ErrBadSignature
	}
	return value, nil
}

func serializeStructuredItem(value signatureValue) string {
	switch value.kind {
	case "string":
		return structuredString(value.text)
	case "boolean":
		return "?" + value.text
	default:
		return value.text
	}
}

type signatureParam struct {
	key   string
	value signatureValue
}

type signatureValue struct {
	kind string
	text string
}

type signatureComponent struct {
	name   string
	params []signatureParam
}

type signatureInput struct {
	label      string
	components []signatureComponent
	params     []signatureParam
}

type structuredParser struct {
	input string
	pos   int
}

func (p *structuredParser) eof() bool { return p.pos >= len(p.input) }

func (p *structuredParser) peek() byte {
	if p.eof() {
		return 0
	}
	return p.input[p.pos]
}

func (p *structuredParser) skipSpaces() {
	for !p.eof() && (p.input[p.pos] == ' ' || p.input[p.pos] == '\t') {
		p.pos++
	}
}

func (p *structuredParser) consume(ch byte) bool {
	if p.peek() == ch {
		p.pos++
		return true
	}
	return false
}

func (p *structuredParser) expect(ch byte) error {
	if !p.consume(ch) {
		return ErrBadSignature
	}
	return nil
}

func tokenChar(ch byte) bool {
	if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' {
		return true
	}
	switch ch {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

func (p *structuredParser) token() (string, error) {
	start := p.pos
	for !p.eof() && tokenChar(p.input[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return "", ErrBadSignature
	}
	return p.input[start:p.pos], nil
}

func (p *structuredParser) quoted() (string, error) {
	if err := p.expect('"'); err != nil {
		return "", err
	}
	var out strings.Builder
	for !p.eof() {
		ch := p.input[p.pos]
		p.pos++
		switch ch {
		case '"':
			return out.String(), nil
		case '\\':
			if p.eof() {
				return "", ErrBadSignature
			}
			escaped := p.input[p.pos]
			p.pos++
			if escaped != '"' && escaped != '\\' {
				return "", ErrBadSignature
			}
			out.WriteByte(escaped)
		default:
			if ch < 0x20 || ch == 0x7f {
				return "", ErrBadSignature
			}
			out.WriteByte(ch)
		}
	}
	return "", ErrBadSignature
}

func (p *structuredParser) item() (signatureValue, error) {
	switch {
	case p.peek() == '"':
		value, err := p.quoted()
		return signatureValue{kind: "string", text: value}, err
	case p.peek() >= '0' && p.peek() <= '9' || p.peek() == '-':
		start := p.pos
		if p.peek() == '-' {
			p.pos++
		}
		digits := p.pos
		for !p.eof() && p.input[p.pos] >= '0' && p.input[p.pos] <= '9' {
			p.pos++
		}
		if p.pos == digits {
			return signatureValue{}, ErrBadSignature
		}
		return signatureValue{kind: "integer", text: p.input[start:p.pos]}, nil
	case p.peek() == ':':
		start := p.pos
		p.pos++
		for !p.eof() && p.input[p.pos] != ':' {
			p.pos++
		}
		if p.eof() {
			return signatureValue{}, ErrBadSignature
		}
		p.pos++
		return signatureValue{kind: "bytes", text: p.input[start:p.pos]}, nil
	case p.peek() == '?':
		p.pos++
		if p.peek() != '0' && p.peek() != '1' {
			return signatureValue{}, ErrBadSignature
		}
		value := p.input[p.pos]
		p.pos++
		return signatureValue{kind: "boolean", text: string(value)}, nil
	default:
		value, err := p.token()
		return signatureValue{kind: "token", text: value}, err
	}
}

func (p *structuredParser) params() ([]signatureParam, error) {
	var params []signatureParam
	seen := map[string]bool{}
	for p.consume(';') {
		p.skipSpaces()
		key, err := p.token()
		if err != nil || seen[key] {
			return nil, ErrBadSignature
		}
		seen[key] = true
		value := signatureValue{kind: "boolean", text: "1"}
		if p.consume('=') {
			value, err = p.item()
			if err != nil {
				return nil, err
			}
		}
		params = append(params, signatureParam{key: key, value: value})
	}
	return params, nil
}

func (p *structuredParser) innerList() ([]signatureComponent, error) {
	if err := p.expect('('); err != nil {
		return nil, err
	}
	components := []signatureComponent{}
	for {
		p.skipSpaces()
		if p.consume(')') {
			return components, nil
		}
		name, err := p.quoted()
		if err != nil {
			return nil, err
		}
		params, err := p.params()
		if err != nil {
			return nil, err
		}
		components = append(components, signatureComponent{name: strings.ToLower(name), params: params})
		if p.eof() {
			return nil, ErrBadSignature
		}
	}
}

func parseSignatureInput(header string) ([]signatureInput, error) {
	p := &structuredParser{input: header}
	inputs := []signatureInput{}
	for {
		p.skipSpaces()
		label, err := p.token()
		if err != nil {
			return nil, err
		}
		if err := p.expect('='); err != nil {
			return nil, err
		}
		components, err := p.innerList()
		if err != nil {
			return nil, err
		}
		if len(components) == 0 {
			return nil, ErrBadSignature
		}
		params, err := p.params()
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, signatureInput{label: label, components: components, params: params})
		p.skipSpaces()
		if p.eof() {
			return inputs, nil
		}
		if err := p.expect(','); err != nil {
			return nil, err
		}
	}
}

func serializeSignatureParams(params []signatureParam) string {
	var out strings.Builder
	for _, param := range params {
		out.WriteByte(';')
		out.WriteString(param.key)
		if param.value.kind == "boolean" && param.value.text == "1" {
			continue
		}
		out.WriteByte('=')
		out.WriteString(serializeStructuredItem(param.value))
	}
	return out.String()
}

func parseSignatureHeader(header string) (map[string][]byte, error) {
	out := make(map[string][]byte)
	for _, entry := range splitTopLevel(header, ',') {
		name, value, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || name == "" {
			return nil, ErrBadSignature
		}
		value = strings.TrimSpace(value)
		if len(value) < 2 || value[0] != ':' || value[len(value)-1] != ':' {
			return nil, ErrBadSignature
		}
		decoded, err := base64.StdEncoding.DecodeString(value[1 : len(value)-1])
		if err != nil || len(decoded) != ed25519.SignatureSize {
			return nil, ErrBadSignature
		}
		if _, duplicate := out[name]; duplicate {
			return nil, ErrBadSignature
		}
		out[name] = decoded
	}
	if len(out) == 0 {
		return nil, ErrBadSignature
	}
	return out, nil
}

func splitTopLevel(input string, separator byte) []string {
	var parts []string
	start, depth := 0, 0
	quoted, escaped := false, false
	for i := 0; i < len(input); i++ {
		ch := input[i]
		if escaped {
			escaped = false
			continue
		}
		if quoted {
			switch ch {
			case '\\':
				escaped = true
			case '"':
				quoted = false
			}
			continue
		}
		switch ch {
		case '"':
			quoted = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if ch == separator && depth == 0 {
				parts = append(parts, input[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, input[start:])
	return parts
}

// signatureAgentURL returns the directory URL of the named dictionary member. An
// empty member means the signature covers the whole header, which must then name
// exactly one agent.
func signatureAgentURL(header, member string) (string, error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", ErrBadSignature
	}
	if strings.HasPrefix(header, `"`) {
		if member != "" {
			return "", ErrBadSignature
		}
		p := &structuredParser{input: header}
		value, err := p.quoted()
		p.skipSpaces()
		if err != nil || !p.eof() {
			return "", ErrBadSignature
		}
		return normalizeAgentURL(value)
	}
	members := splitTopLevel(header, ',')
	if member == "" && len(members) != 1 {
		return "", ErrBadSignature
	}
	if member != "" {
		named := 0
		for _, entry := range members {
			if key, _, ok := strings.Cut(strings.TrimSpace(entry), "="); ok && strings.TrimSpace(key) == member {
				named++
			}
		}
		// The signed value of a repeated member is rejected, so do not fetch for it either.
		if named != 1 {
			return "", ErrBadSignature
		}
	}
	for _, entry := range members {
		parts := splitTopLevel(entry, ';')
		if len(parts) == 0 {
			continue
		}
		key, rawValue, ok := strings.Cut(strings.TrimSpace(parts[0]), "=")
		if !ok || (member != "" && strings.TrimSpace(key) != member) {
			continue
		}
		rawValue = strings.TrimSpace(rawValue)
		var agent string
		if strings.HasPrefix(rawValue, `"`) {
			p := &structuredParser{input: rawValue}
			value, err := p.quoted()
			p.skipSpaces()
			if err != nil || !p.eof() {
				continue
			}
			agent = value
		} else {
			continue
		}
		typeValue := "directory"
		for _, param := range parts[1:] {
			key, value, ok := strings.Cut(strings.TrimSpace(param), "=")
			if ok && strings.TrimSpace(key) == "type" {
				typeValue = strings.TrimSpace(value)
			}
		}
		if typeValue != "directory" && typeValue != "jwks_uri" {
			continue
		}
		return normalizeAgentURL(agent)
	}
	return "", ErrBadSignature
}

func normalizeAgentURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", ErrBadSignature
	}
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" || u.Path == "/" {
		u.Path = DirectoryPath
	}
	return u.String(), nil
}

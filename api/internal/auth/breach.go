package auth

import (
	"context"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const pwnedPasswordsRangeURL = "https://api.pwnedpasswords.com/range/"
const maxPwnedPasswordsResponse = 1 << 20

// BreachChecker reports how many times a password appears in a breach
// corpus; zero means it does not.
type BreachChecker interface {
	Breaches(ctx context.Context, password string) (int, error)
}

// PwnedPasswordsChecker checks passwords through the Pwned Passwords range
// API. Only the first five characters of the SHA-1 lookup key leave the CMS.
type PwnedPasswordsChecker struct {
	baseURL string
	client  *http.Client
}

// NewPwnedPasswordsChecker returns a checker with the production service URL
// and a bounded HTTP client.
func NewPwnedPasswordsChecker() *PwnedPasswordsChecker {
	return newPwnedPasswordsChecker(pwnedPasswordsRangeURL, &http.Client{Timeout: 3 * time.Second})
}

func newPwnedPasswordsChecker(baseURL string, client *http.Client) *PwnedPasswordsChecker {
	return &PwnedPasswordsChecker{baseURL: baseURL, client: client}
}

// Breaches reports how many times password appears in the breach corpus.
// SHA-1 is the service's lookup key format, not the credential storage hash.
func (c *PwnedPasswordsChecker) Breaches(ctx context.Context, password string) (int, error) {
	sum := sha1.Sum([]byte(password))
	key := strings.ToUpper(hex.EncodeToString(sum[:]))
	prefix, suffix := key[:5], key[5:]
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+prefix, nil)
	if err != nil {
		return 0, fmt.Errorf("build breached password request: %w", err)
	}
	req.Header.Set("User-Agent", "sill-password-check")
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("query breached password service: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("query breached password service: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPwnedPasswordsResponse+1))
	if err != nil {
		return 0, fmt.Errorf("read breached password response: %w", err)
	}
	if len(body) > maxPwnedPasswordsResponse {
		return 0, fmt.Errorf("read breached password response: over %d bytes", maxPwnedPasswordsResponse)
	}

	count := 0
	for line := range strings.Lines(string(body)) {
		candidate, seen, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || len(candidate) != len(suffix) {
			continue
		}
		n, err := strconv.Atoi(seen)
		if err != nil || n < 0 {
			continue
		}
		count = subtle.ConstantTimeSelect(subtle.ConstantTimeCompare([]byte(strings.ToUpper(candidate)), []byte(suffix)), n, count)
	}
	return count, nil
}

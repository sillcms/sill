package deploy

import (
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestRedactStaticTokenCatchesEncodedAndTruncatedForms(t *testing.T) {
	const token = "pub_Zx9/Qm+7aB3kL0pR4sT8vW2yC6"
	leaks := map[string]string{
		"exact":            "token=" + token,
		"truncated":        "Authorization: Bearer " + token[:10] + "...",
		"middle":           "saw ..." + token[6:18] + "...",
		"query-escaped":    "GET /api?token=" + url.QueryEscape(token),
		"path-escaped":     "GET /api/" + url.PathEscape(token) + "/x",
		"base64":           "x-token: " + base64.StdEncoding.EncodeToString([]byte(token)),
		"base64-url":       "x-token: " + base64.RawURLEncoding.EncodeToString([]byte(token)),
		"basic-auth":       "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("cms:"+token)),
		"basic-auth-long":  "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("build:"+token)),
		"base64-truncated": "x-token: " + base64.StdEncoding.EncodeToString([]byte(token))[:12] + "…",
	}
	for name, line := range leaks {
		t.Run(name, func(t *testing.T) {
			out := redactStaticToken("before\n"+line+"\nafter", token)
			if out == "before\n"+line+"\nafter" || !strings.HasPrefix(out, "before\n") || !strings.HasSuffix(out, "\nafter") {
				t.Fatalf("redacted output = %q", out)
			}
			for _, part := range strings.Split(out, "\n") {
				if part != "before" && part != "after" && part != "[redacted line]" && part != "token=[redacted]" {
					t.Fatalf("line %q survives redaction of %q", part, line)
				}
			}
		})
	}
	if out := redactStaticToken("error: module not found", token); out != "error: module not found" {
		t.Fatalf("unrelated output changed: %q", out)
	}
}

func TestRedactStaticTokenCatchesLowercaseEscapesAndHex(t *testing.T) {
	// Every 8-character run of this token holds a character that gets escaped,
	// so only an escape-aware match finds it.
	const token = "a/b+c/d+e/f+g/h+i/j"
	lowerEscapes := regexp.MustCompile(`%[0-9A-F]{2}`).ReplaceAllStringFunc(url.QueryEscape(token), strings.ToLower)
	leaks := map[string]string{
		"lowercase-escaped": "GET /api?token=" + lowerEscapes,
		"mixed-escaped":     "GET /api?token=" + strings.Replace(url.QueryEscape(token), "%2F", "%2f", 1),
		"hex":               "token " + hex.EncodeToString([]byte(token)),
		"hex-upper":         "token " + strings.ToUpper(hex.EncodeToString([]byte(token))),
		"hex-prefix":        "token " + hex.EncodeToString([]byte(token))[:16] + "...",
	}
	for name, line := range leaks {
		t.Run(name, func(t *testing.T) {
			if out := redactStaticToken("before\n"+line+"\nafter", token); out != "before\n[redacted line]\nafter" {
				t.Fatalf("redacted output = %q", out)
			}
		})
	}
	const unrelated = "asset index-3f9a1c2b7d4e5f60.js built"
	if out := redactStaticToken(unrelated, token); out != unrelated {
		t.Fatalf("unrelated output changed: %q", out)
	}
}

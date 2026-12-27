package mcpserver

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"gocms/api/internal/auth"
)

func TestAListOfCallsIsRefused(t *testing.T) {
	s := newMCPTestServer(t)
	token, _ := createToken(t, s.auth, auth.RoleContributor)

	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for name, tc := range map[string]struct {
		body   string
		status int
		answer string
	}{
		"one call":                      {call, http.StatusOK, `"list_entries"`},
		"one call after white space":    {"\r\n\t " + call, http.StatusOK, `"list_entries"`},
		"two calls":                     {"[" + call + "," + call + "]", http.StatusBadRequest, "one call per request"},
		"a list with one call":          {"[" + call + "]", http.StatusBadRequest, "one call per request"},
		"a list after white space":      {"\r\n\t [" + call + "]", http.StatusBadRequest, "one call per request"},
		"a list after much white space": {strings.Repeat(" ", 10_000) + "[" + call + "]", http.StatusBadRequest, "one call per request"},
	} {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.url, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			got, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != tc.status || !strings.Contains(string(got), tc.answer) {
				t.Errorf("status %d, body %.200q, want %d and %q", res.StatusCode, got, tc.status, tc.answer)
			}
		})
	}
}

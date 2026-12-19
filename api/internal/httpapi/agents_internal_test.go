package httpapi

import (
	"fmt"
	"net"
	"net/url"
	"testing"
)

func TestReachErrStateTimedOutDNSIsAnError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"dns timeout", fmt.Errorf("lookup: %w", &net.DNSError{Err: "i/o timeout", Name: "site.test", IsTimeout: true}), reachError},
		{"dns not found", fmt.Errorf("lookup: %w", &net.DNSError{Err: "no such host", Name: "site.test", IsNotFound: true}), reachNotReachable},
		{"refused", &net.OpError{Op: "dial", Err: fmt.Errorf("connection refused")}, reachNotReachable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := reachErrState(c.err); got != c.want {
				t.Errorf("reachErrState() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestAgentReachabilityHidesAnUnparsableSiteURL(t *testing.T) {
	got := agentReachability(t.Context(), "http://user:pw@site.test/%zz")
	if got.BaseURL != "" {
		t.Errorf("BaseURL = %q, want empty", got.BaseURL)
	}
	for _, p := range agentPaths {
		if got.Paths[p] != reachError {
			t.Errorf("Paths[%s] = %q, want %q", p, got.Paths[p], reachError)
		}
	}
}

func TestPreviewURLKeepsTheSiteHost(t *testing.T) {
	for _, path := range []string{
		"/blog/@evil.example/",
		"//evil.example/x/",
		"/blog/x?u=http://evil.example#f/",
		"/blog/x\\@evil.example/",
		"/../../evil.example/",
	} {
		got, err := previewURL("https://user:secret@example.test/base/", path)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		u, err := url.Parse(got)
		if err != nil {
			t.Fatalf("%q built %q: %v", path, got, err)
		}
		if u.Host != "example.test" || u.Path != "/base"+path || u.RawQuery != "" || u.Fragment != "" {
			t.Errorf("%q built %q: host %q path %q query %q fragment %q", path, got, u.Host, u.Path, u.RawQuery, u.Fragment)
		}
	}
}

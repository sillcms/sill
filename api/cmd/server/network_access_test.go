package main

import (
	"bytes"
	"log/slog"
	"net/netip"
	"strings"
	"testing"

	"gocms/api/internal/config"
	"gocms/api/internal/netaccess"
)

func TestNetworkAccessFollowerFromConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name string
		use  string
		warn bool
	}{
		{"with a network for people", "all", false},
		{"without a network for people", "tokens", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rule := netaccess.Rule{Mode: "on", Networks: []netaccess.Network{{ID: "203.0.113.0/28/" + tt.use, Name: "Office", Range: netip.MustParsePrefix("203.0.113.0/28"), Use: tt.use}}}
			cfg := config.Config{AdminNetworkAccessRule: &rule, AdminNetworkAccessSource: "ADMIN_NETWORK_ACCESS"}
			prevLog := slog.Default()
			t.Cleanup(func() { slog.SetDefault(prevLog) })
			var log bytes.Buffer
			slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))

			follower := newNetworkAccessFollower(nil, cfg)
			current, ready := follower.Current()
			if !ready || !follower.Configured() || current.Mode != "on" || len(current.Networks) != 1 {
				t.Fatalf("current = %+v, ready %v, configured %v; want the configured rule at once", current, ready, follower.Configured())
			}
			text := log.String()
			if !strings.Contains(text, "network access rule loaded") || !strings.Contains(text, "source=ADMIN_NETWORK_ACCESS") || !strings.Contains(text, "mode=on") || !strings.Contains(text, "networks=1") {
				t.Fatalf("startup information missing from log: %s", text)
			}
			if strings.Contains(text, "203.0.113") {
				t.Fatalf("startup log contains a network address: %s", text)
			}
			if got := strings.Contains(text, "no network for people"); got != tt.warn {
				t.Fatalf("people warning present = %v, want %v; log %s", got, tt.warn, text)
			}
		})
	}
}

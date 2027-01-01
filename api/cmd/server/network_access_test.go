package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/config"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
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

			follower := newNetworkAccessFollower(t.Context(), nil, cfg)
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

func TestNetworkAccessStartupReadsBeforeReturning(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	if _, err := store.Save(t.Context(), "watch", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	follower := newNetworkAccessFollower(t.Context(), store, config.Config{})
	rule, ready := follower.Current()
	if !ready || rule.Mode != "watch" {
		t.Fatalf("startup rule = %+v, ready %v, want watch before serving", rule, ready)
	}
}

type startupReadDeadline struct{ remaining time.Duration }

func (s *startupReadDeadline) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM network_access") {
		if deadline, ok := ctx.Deadline(); ok {
			s.remaining = time.Until(deadline)
		}
	}
	return ctx
}
func (*startupReadDeadline) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestNetworkAccessStartupBoundsAndLogsFirstRead(t *testing.T) {
	seed := testdb.Open(t)
	cfg := seed.Config()
	trace := &startupReadDeadline{}
	cfg.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	newNetworkAccessFollower(t.Context(), netaccess.NewStore(pool, nil), config.Config{})
	if trace.remaining < 4*time.Second || trace.remaining > 5*time.Second {
		t.Errorf("read deadline remaining = %s, want at most five seconds", trace.remaining)
	}
	pool.Close()
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(previous)
	follower := newNetworkAccessFollower(t.Context(), netaccess.NewStore(pool, nil), config.Config{})
	if _, ready := follower.Current(); ready {
		t.Error("failed startup read made follower ready")
	}
	if !strings.Contains(log.String(), "event=netaccess.initial_read_failed") {
		t.Errorf("startup failure missing from log: %s", log.String())
	}
}

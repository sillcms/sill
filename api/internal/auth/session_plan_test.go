package auth

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// policyQueries keeps the statements that read a one-row policy table next to
// sessions or users.
type policyQueries struct {
	mu   sync.Mutex
	seen map[string][]any
}

func (q *policyQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "_policy") && (strings.Contains(data.SQL, "admin_sessions s") || strings.Contains(data.SQL, "users u")) {
		q.mu.Lock()
		q.seen[data.SQL] = data.Args
		q.mu.Unlock()
	}
	return ctx
}

func (*policyQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Above jit_above_cost PostgreSQL compiles a statement, which takes far longer
// than looking up a session, and every admin request looks one up.
func TestSessionAndUserQueriesAreNotCompiled(t *testing.T) {
	s := newTrustSite(t)
	u, secret := s.person(RoleEditor)

	queries := &policyQueries{seen: map[string][]any{}}
	config := s.pool.Config()
	config.ConnConfig.Tracer = queries
	traced, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(traced.Close)
	s.store.pool = traced

	token := s.trust(u, secret).SessionToken
	_, session, err := s.store.ResolveSession(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	for what, use := range map[string]func() error{
		"active user":  func() error { _, err := s.store.ActiveSessionUser(t.Context(), session.ID); return err },
		"extend":       func() error { _, err := s.store.ExtendSession(t.Context(), session.ID); return err },
		"end":          func() error { _, err := s.store.SessionEndsAt(t.Context(), session.ID); return err },
		"list":         func() error { _, err := s.store.ListSessions(t.Context(), u.ID, session.ID, 50, 0); return err },
		"profile":      func() error { _, err := s.store.Profile(t.Context(), u.ID); return err },
		"users":        func() error { _, _, err := s.store.ListDirectory(t.Context(), UserFilter{Limit: 50}); return err },
		"policy":       func() error { _, err := s.store.PutTwoFactorPolicy(t.Context(), TwoFactorPolicyInput{}); return err },
		"ended tokens": func() error { return NewCleanupWorker(traced, 90*day, "localhost").Work(t.Context(), nil) },
	} {
		if err := use(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	tx, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	// As on a site: nothing ever analyzed these tables. TRUNCATE makes PostgreSQL
	// forget what it counted, and the owner of the tables may run it.
	for _, table := range []string{"session_policy", "two_factor_policy"} {
		if _, err := tx.Exec(t.Context(), `TRUNCATE `+table); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), `INSERT INTO `+table+` (id) VALUES (true)`); err != nil {
			t.Fatal(err)
		}
	}
	if len(queries.seen) < 10 {
		t.Errorf("%d statements seen, want those of every call above", len(queries.seen))
	}
	for sql, args := range queries.seen {
		var out []byte
		if err := tx.QueryRow(t.Context(), `EXPLAIN (FORMAT JSON) `+sql, args...).Scan(&out); err != nil {
			t.Fatalf("explain %s: %v", sql, err)
		}
		var plans []struct {
			Plan struct {
				Cost float64 `json:"Total Cost"`
			}
		}
		if err := json.Unmarshal(out, &plans); err != nil {
			t.Fatal(err)
		}
		if cost := plans[0].Plan.Cost; cost > 100_000 {
			t.Errorf("cost %.0f, want at most the default jit_above_cost of 100000:\n%s", cost, sql)
		}
	}
}

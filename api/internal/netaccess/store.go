package netaccess

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/audit"
	"gocms/api/internal/db"
)

var ErrChanged = db.Conflict("network access changed since it was read")
var ErrWouldLockOut = errors.New("would_lock_out")

type State struct {
	Rule
	Version   uuid.UUID  `json:"version"`
	ConfirmBy *time.Time `json:"confirm_by"`
	Former    *Rule      `json:"-"`
}

// AuditName says in the audit log which of the two checks the rule turned on,
// and whose gateway it trusts.
func (r Rule) AuditName() string {
	name := "networks " + r.Mode + ", gateway " + cmp.Or(r.Gateway.Mode, "off")
	if r.Gateway.Provider != "" {
		name += " (" + strings.TrimSpace(r.Gateway.TeamDomain+" "+r.Gateway.Audience) + ")"
	}
	return name
}

// Settled is the state that applies at now: past an unconfirmed deadline, the
// former rule with nothing left to confirm.
func (s State) Settled(now time.Time) State {
	if s.ConfirmBy != nil && !now.Before(*s.ConfirmBy) && s.Former != nil {
		return State{Rule: *s.Former, Version: s.Version}
	}
	return s
}

func (s State) Effective(now time.Time) Rule {
	return s.Settled(now).Rule
}

type Store struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

func NewStore(pool *pgxpool.Pool, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{pool: pool, now: now}
}

const stateColumns = `mode, networks, gateway, version, confirm_by, former`

func scanState(row pgx.Row) (State, error) {
	var s State
	err := row.Scan(&s.Mode, &s.Networks, &s.Gateway, &s.Version, &s.ConfirmBy, &s.Former)
	if errors.Is(err, pgx.ErrNoRows) {
		return State{Rule: Rule{Mode: "off", Networks: []Network{}, Gateway: Gateway{Mode: "off"}}}, nil
	}
	return normalizeState(s), err
}

func normalizeState(s State) State {
	s.Rule = normalizeRule(s.Rule)
	if s.Former != nil {
		former := normalizeRule(*s.Former)
		s.Former = &former
	}
	return s
}

func normalizeRule(rule Rule) Rule {
	if rule.Gateway.Mode == "" {
		rule.Gateway.Mode = "off"
	}
	return rule
}

func (s *Store) Read(ctx context.Context) (State, error) {
	return scanState(s.pool.QueryRow(ctx, `SELECT `+stateColumns+` FROM network_access WHERE id`))
}

// ReadSettled reads the state that applies now, also between a missed deadline
// and the write that ends it.
func (s *Store) ReadSettled(ctx context.Context) (State, error) {
	state, err := s.Read(ctx)
	if err != nil {
		return State{}, err
	}
	return state.Settled(s.now()), nil
}

// Save stores a rule. Turning it on starts the wait for a confirmation. The
// stored gateway stays as it is.
func (s *Store) Save(ctx context.Context, mode string, inputs []NetworkInput, version, actor uuid.UUID, address string, trusted []netip.Prefix) (State, error) {
	return s.save(ctx, mode, inputs, nil, version, actor, address, trusted, true)
}

// SaveWithGateway stores networks and gateway as one rule. A nil gateway keeps
// the stored one.
func (s *Store) SaveWithGateway(ctx context.Context, mode string, inputs []NetworkInput, gateway *Gateway, version, actor uuid.UUID, address string, trusted []netip.Prefix) (State, error) {
	return s.save(ctx, mode, inputs, gateway, version, actor, address, trusted, true)
}

// SaveUnapplied stores a rule on a server that applies none. Nobody tries the
// rule out there, so it stays without a confirmation.
func (s *Store) SaveUnapplied(ctx context.Context, mode string, inputs []NetworkInput, version, actor uuid.UUID, address string, trusted []netip.Prefix) (State, error) {
	return s.save(ctx, mode, inputs, nil, version, actor, address, trusted, false)
}

// SaveUnappliedWithGateway is SaveWithGateway on a server that applies none.
func (s *Store) SaveUnappliedWithGateway(ctx context.Context, mode string, inputs []NetworkInput, gateway *Gateway, version, actor uuid.UUID, address string, trusted []netip.Prefix) (State, error) {
	return s.save(ctx, mode, inputs, gateway, version, actor, address, trusted, false)
}

func (s *Store) save(ctx context.Context, mode string, inputs []NetworkInput, gateway *Gateway, version, actor uuid.UUID, address string, trusted []netip.Prefix, wait bool) (State, error) {
	rule, err := Validate(mode, inputs, trusted)
	if err != nil {
		return State{}, err
	}
	var checkedGateway *Gateway
	if gateway != nil {
		valid, err := ValidateGateway(*gateway)
		if err != nil {
			return State{}, err
		}
		checkedGateway = &valid
	}
	if mode == "on" && !Check(address, false, rule).Allowed {
		return State{}, ErrWouldLockOut
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (State, error) {
		current, err := lockState(ctx, tx, version)
		if err != nil {
			return State{}, err
		}
		now := s.now()
		carried := current.Effective(now)
		former := carried
		if current.ConfirmBy != nil && now.Before(*current.ConfirmBy) && current.Former != nil {
			former = *current.Former
		}
		rule.Gateway = carried.Gateway
		if checkedGateway != nil {
			rule.Gateway = *checkedGateway
		}
		next := State{Rule: withLastUse(rule, carried)}
		gatewayNeedsWait := rule.Gateway.Mode == "on" && (former.Gateway.Mode != "on" || former.Gateway != rule.Gateway)
		if wait && (mode == "on" || gatewayNeedsWait) {
			deadline := now.Add(10 * time.Minute)
			next.ConfirmBy, next.Former = &deadline, &former
		}
		return writeState(ctx, tx, next, actor, now)
	})
}

// withLastUse carries over when each unchanged range of former was last used.
func withLastUse(rule, former Rule) Rule {
	for i, network := range rule.Networks {
		for _, old := range former.Networks {
			if old.ID == network.ID && old.Range == network.Range {
				rule.Networks[i].LastUsedAt = old.LastUsedAt
			}
		}
	}
	return rule
}

func lockState(ctx context.Context, tx pgx.Tx, version uuid.UUID) (State, error) {
	if _, err := tx.Exec(ctx, `LOCK TABLE network_access IN EXCLUSIVE MODE`); err != nil {
		return State{}, err
	}
	current, err := scanState(tx.QueryRow(ctx, `SELECT `+stateColumns+` FROM network_access WHERE id`))
	if err != nil {
		return State{}, err
	}
	if current.Version != version {
		return State{}, ErrChanged
	}
	return current, nil
}

func writeState(ctx context.Context, tx pgx.Tx, state State, actor uuid.UUID, now time.Time) (State, error) {
	var updatedBy *uuid.UUID
	if actor != uuid.Nil {
		updatedBy = &actor
	}
	saved, err := scanState(tx.QueryRow(ctx, `INSERT INTO network_access (id, mode, networks, gateway, confirm_by, former, updated_by, updated_at)
		VALUES (true, $1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO UPDATE SET mode = EXCLUDED.mode, networks = EXCLUDED.networks, gateway = EXCLUDED.gateway,
		confirm_by = EXCLUDED.confirm_by, former = EXCLUDED.former, updated_by = EXCLUDED.updated_by,
		updated_at = EXCLUDED.updated_at, version = gen_random_uuid() RETURNING `+stateColumns,
		state.Mode, state.Networks, normalizeRule(state.Rule).Gateway, state.ConfirmBy, state.Former, updatedBy, now))
	if err != nil {
		return State{}, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify('network_access', '')`); err != nil {
		return State{}, err
	}
	return saved, nil
}

func (s *Store) Confirm(ctx context.Context, version uuid.UUID, address string, actor uuid.UUID, trusted []netip.Prefix) (State, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (State, error) {
		current, err := lockState(ctx, tx, version)
		if err != nil {
			return State{}, err
		}
		if current.ConfirmBy == nil || !s.now().Before(*current.ConfirmBy) {
			return State{}, ErrChanged
		}
		if current.Mode == "on" {
			addr, err := netip.ParseAddr(address)
			if err != nil || !Check(address, false, current.Rule).Allowed {
				return State{}, ErrWouldLockOut
			}
			for _, proxy := range trusted {
				if proxy.Contains(addr.Unmap()) {
					return State{}, ErrWouldLockOut
				}
			}
		}
		current.ConfirmBy, current.Former = nil, nil
		return writeState(ctx, tx, current, actor, s.now())
	})
}

func (s *Store) Revert(ctx context.Context, version uuid.UUID) (State, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (State, error) {
		current, err := lockState(ctx, tx, version)
		if err != nil {
			return State{}, err
		}
		if current.ConfirmBy == nil || s.now().Before(*current.ConfirmBy) || current.Former == nil {
			return State{}, ErrChanged
		}
		saved, err := writeState(ctx, tx, State{Rule: *current.Former}, uuid.Nil, s.now())
		if err != nil {
			return State{}, err
		}
		if err := audit.RecordSystemTx(ctx, tx, "network_access.reverted", "setting", "network-access", saved.AuditName(), len(saved.Networks)); err != nil {
			return State{}, err
		}
		return saved, nil
	})
}

type AttemptRow struct {
	Address      string    `json:"address"`
	Kind         string    `json:"kind"`
	Subject      string    `json:"subject"`
	Day          string    `json:"day"`
	Reason       string    `json:"reason"`
	Count        int64     `json:"count"`
	BlockedCount int64     `json:"blocked_count"`
	LastAt       time.Time `json:"last_at"`
}

// ListAttempts reads the stored blocked-attempt counts newest first.
func (s *Store) ListAttempts(ctx context.Context, limit, offset int) ([]AttemptRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT address, kind, subject, day::text, reason, count, blocked_count, last_at
		FROM network_access_attempts ORDER BY last_at DESC, address, kind, subject, day, reason LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AttemptRow{}
	for rows.Next() {
		var row AttemptRow
		if err := rows.Scan(&row.Address, &row.Kind, &row.Subject, &row.Day, &row.Reason, &row.Count, &row.BlockedCount, &row.LastAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

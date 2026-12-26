package auth

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

var (
	// ErrConnectedAccountNotFound means the identity is unknown or belongs to
	// someone else; the API answers both the same way.
	ErrConnectedAccountNotFound = db.NotFound("connected account not found")
	// ErrOIDCProviderConnected means the user already has an account of the
	// configured provider.
	ErrOIDCProviderConnected = db.Conflict("an account from this provider is already connected")
	// ErrLastSignInWay means the removal would leave the user without a way in
	// that the rules in force accept.
	ErrLastSignInWay = db.Conflict("this would leave no way to sign in")
)

// ConnectedAccount is the safe API view of one linked provider account. It
// never carries the subject or another provider claim.
type ConnectedAccount struct {
	ID          uuid.UUID `json:"id"`
	Provider    string    `json:"provider"`
	Email       string    `json:"email"`
	ConnectedAt time.Time `json:"connected_at"`
	Current     bool      `json:"current"`
}

func oidcIssuerSpellings(issuer string) []string {
	if issuer == googleIssuer || issuer == googleIssuerHost {
		return []string{googleIssuer, googleIssuerHost}
	}
	return []string{issuer}
}

func (s *Store) oidcIssuers() []string {
	if s.oidc == nil {
		return nil
	}
	return oidcIssuerSpellings(s.oidc.cfg.IssuerURL)
}

// OIDCStateIsConnect reports whether state started as a connect. The callback
// uses it only to choose where a refusal sends the browser; finishing the
// state checks it again.
func (s *Store) OIDCStateIsConnect(ctx context.Context, state string) bool {
	if state == "" || s.oidc == nil {
		return false
	}
	hash := HashToken(state)
	var connect bool
	if err := s.pool.QueryRow(ctx, `SELECT connect_user_id IS NOT NULL FROM oidc_sign_in_states WHERE state_hash = $1`, hash[:]).Scan(&connect); err != nil {
		return false
	}
	return connect
}

// StartOIDCConnect records a single-use connect state for the user's current
// browser session and returns the provider's authorization URL.
func (s *Store) StartOIDCConnect(ctx context.Context, userID, sessionID uuid.UUID) (OIDCStart, error) {
	o := s.oidc
	if o == nil {
		return OIDCStart{}, ErrOIDCDisabled
	}
	sess, _, _, err := scanSessionUser(s.pool.QueryRow(ctx, `SELECT `+sessionUserCols+`
		FROM admin_sessions s JOIN users u ON u.id = s.user_id CROSS JOIN `+oneSessionPolicy+`
		WHERE s.id = $1 AND s.second_factor_state = 'verified' AND`+s.activeSession("$2"), sessionID, s.passkeyRP()))
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (sess.UserID != userID || sess.impersonationID != nil) {
		return OIDCStart{}, ErrInvalidToken
	}
	if err != nil {
		return OIDCStart{}, err
	}
	var connected bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_identities WHERE user_id = $1 AND issuer = ANY($2))`,
		userID, s.oidcIssuers()).Scan(&connected); err != nil {
		return OIDCStart{}, err
	}
	if connected {
		return OIDCStart{}, ErrOIDCProviderConnected
	}
	return s.startOIDC(ctx, o, o.cfg.AdminURL+"/account/security", false, nil, nil, &userID, &sessionID)
}

// CountOIDCUsers counts the users with an account of the configured provider.
func (s *Store) CountOIDCUsers(ctx context.Context) (int, error) {
	if s.oidc == nil {
		return 0, nil
	}
	var count int
	err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT user_id) FROM user_identities WHERE issuer = ANY($1)`, s.oidcIssuers()).Scan(&count)
	return count, err
}

// ListConnectedAccounts returns the user's linked provider accounts, newest
// first. An account of the provider configured now takes the provider's display
// name; an old configuration's issuer is all that is known of it.
func (s *Store) ListConnectedAccounts(ctx context.Context, userID uuid.UUID) ([]ConnectedAccount, error) {
	issuers := s.oidcIssuers()
	rows, err := s.pool.Query(ctx, `SELECT id, issuer, email, created_at, issuer = ANY($2)
		FROM user_identities WHERE user_id = $1 ORDER BY created_at DESC, id`, userID, issuers)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ConnectedAccount, error) {
		var a ConnectedAccount
		var issuer string
		if err := row.Scan(&a.ID, &issuer, &a.Email, &a.ConnectedAt, &a.Current); err != nil {
			return ConnectedAccount{}, err
		}
		a.Provider = issuer
		if a.Current && s.oidc != nil {
			a.Provider = s.oidc.cfg.Name
		}
		return a, nil
	})
}

// hasSignInWay reports whether the user keeps a password, a passkey this
// server accepts, or an account of the configured provider. Call it inside the
// removal's transaction, after the user row lock and the removal.
func (s *Store) hasSignInWay(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (bool, error) {
	var way bool
	err := tx.QueryRow(ctx, `SELECT password_hash IS NOT NULL
		OR EXISTS (SELECT 1 FROM passkey_credentials
			WHERE user_id = $1 AND rp_id = $2 AND NOT clone_warning AND NOT needs_password)
		OR EXISTS (SELECT 1 FROM user_identities WHERE user_id = $1 AND issuer = ANY($3))
		FROM users WHERE id = $1`, userID, s.passkeyRP(), s.oidcIssuers()).Scan(&way)
	return way, err
}

// DisconnectConnectedAccount removes one of the user's provider accounts,
// returns the email to Sill when that provider managed it, and ends the user's
// other sessions that single sign-on started. It refuses the removal that
// would leave no way to sign in.
func (s *Store) DisconnectConnectedAccount(ctx context.Context, userID, identityID, keepSessionID uuid.UUID) (ConnectedAccount, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (ConnectedAccount, error) {
		// The lock waits out a sign-in or another removal in flight, as
		// removeSignInMethod does, so two removals cannot both pass their check.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
			return ConnectedAccount{}, err
		}
		if err := keepDays(ctx, tx, s.passkeyRP(), userID); err != nil {
			return ConnectedAccount{}, err
		}
		var out ConnectedAccount
		var issuer string
		var managedBy *string
		err := tx.QueryRow(ctx, `SELECT i.id, i.issuer, i.email, i.created_at,
				(SELECT email_managed_by FROM users WHERE id = $2)
			FROM user_identities i WHERE i.id = $1 FOR UPDATE`, identityID, userID).
			Scan(&out.ID, &issuer, &out.Email, &out.ConnectedAt, &managedBy)
		if errors.Is(err, pgx.ErrNoRows) {
			return ConnectedAccount{}, ErrConnectedAccountNotFound
		}
		if err != nil {
			return ConnectedAccount{}, err
		}
		var owner uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT user_id FROM user_identities WHERE id = $1`, identityID).Scan(&owner); err != nil {
			return ConnectedAccount{}, err
		}
		if owner != userID {
			return ConnectedAccount{}, ErrConnectedAccountNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM user_identities WHERE id = $1 AND user_id = $2`, identityID, userID); err != nil {
			return ConnectedAccount{}, err
		}
		way, err := s.hasSignInWay(ctx, tx, userID)
		if err != nil {
			return ConnectedAccount{}, err
		}
		if !way {
			return ConnectedAccount{}, ErrLastSignInWay
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE user_id = $1 AND id <> $2 AND method = 'oidc'`, userID, keepSessionID); err != nil {
			return ConnectedAccount{}, err
		}
		out.Current = false
		out.Provider = issuer
		if s.oidc != nil {
			for _, spelling := range s.oidcIssuers() {
				if issuer == spelling {
					out.Current = true
					out.Provider = s.oidc.cfg.Name
				}
			}
		}
		if out.Current && managedBy != nil && *managedBy == out.Provider {
			if _, err := tx.Exec(ctx, `UPDATE users SET email_managed_by = NULL, updated_at = now() WHERE id = $1`, userID); err != nil {
				return ConnectedAccount{}, err
			}
		}
		if s.emailJobs != nil {
			if _, err := s.emailJobs.InsertTx(ctx, tx, OIDCDisconnectedMailArgs{UserID: userID, Provider: out.Provider, Email: out.Email}, nil); err != nil {
				return ConnectedAccount{}, err
			}
		}
		return out, nil
	})
}

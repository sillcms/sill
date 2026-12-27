package auth

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/config"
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
	ProviderKey string    `json:"provider_key,omitempty"`
	Email       string    `json:"email,omitempty"`
	Username    string    `json:"username,omitempty"`
	ConnectedAt time.Time `json:"connected_at"`
	Current     bool      `json:"current"`
}

// AccountName is the email or username shown for the account.
func (a ConnectedAccount) AccountName() string {
	if a.Email != "" {
		return a.Email
	}
	return a.Username
}

func oidcIssuerSpellings(issuer string) []string {
	return config.OIDCIssuerSpellings(issuer)
}

// oidcIssuers is empty, never nil, without a provider: pgx sends nil as NULL,
// and issuer = ANY(NULL) is NULL instead of false.
func (s *Store) oidcIssuers() []string {
	issuers := []string{}
	if s.oidc != nil {
		issuers = oidcIssuerSpellings(s.oidc.cfg.IssuerURL)
	}
	for _, key := range s.oidcOrder {
		issuers = append(issuers, oidcIssuerSpellings(s.oidcFurther[key].cfg.IssuerURL)...)
	}
	return issuers
}

func (s *Store) oidcProviderForIssuer(issuer string) *oidcSignIn {
	if s.oidc != nil && slices.Contains(oidcIssuerSpellings(s.oidc.cfg.IssuerURL), issuer) {
		return s.oidc
	}
	for _, key := range s.oidcOrder {
		if slices.Contains(oidcIssuerSpellings(s.oidcFurther[key].cfg.IssuerURL), issuer) {
			return s.oidcFurther[key]
		}
	}
	return nil
}

// OIDCStateKind reports whether state started as a connect at this provider,
// and whether it started at another provider. The callback uses it only to
// choose where a refusal sends the browser and whether the binding cookie is
// still needed; finishing the state checks it again.
func (s *Store) OIDCStateKind(ctx context.Context, providerKey, state string) (connect, otherProvider bool) {
	if state == "" || s.oidcProvider(providerKey) == nil {
		return false, false
	}
	hash := HashToken(state)
	if err := s.pool.QueryRow(ctx, `SELECT connect_user_id IS NOT NULL AND provider_key = $2, provider_key <> $2
		FROM oidc_sign_in_states WHERE state_hash = $1`, hash[:], providerKey).Scan(&connect, &otherProvider); err != nil {
		return false, false
	}
	return connect, otherProvider
}

// StartOIDCConnect records a single-use connect state for the user's current
// browser session and returns the provider's authorization URL.
func (s *Store) StartOIDCConnect(ctx context.Context, userID, sessionID uuid.UUID) (OIDCStart, error) {
	return s.StartOIDCConnectForProvider(ctx, OIDCMainProviderKey, userID, sessionID)
}

// StartOIDCConnectForProvider is StartOIDCConnect for the provider key names.
func (s *Store) StartOIDCConnectForProvider(ctx context.Context, providerKey string, userID, sessionID uuid.UUID) (OIDCStart, error) {
	o := s.oidcProvider(providerKey)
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
		userID, oidcIssuerSpellings(o.cfg.IssuerURL)).Scan(&connected); err != nil {
		return OIDCStart{}, err
	}
	if connected {
		return OIDCStart{}, ErrOIDCProviderConnected
	}
	return s.startOIDC(ctx, o, o.cfg.AdminURL+"/account/security", false, nil, nil, &userID, &sessionID)
}

// CountOIDCUsers counts the users with an account of the main provider.
func (s *Store) CountOIDCUsers(ctx context.Context) (int, error) {
	return s.CountOIDCUsersForProvider(ctx, OIDCMainProviderKey)
}

// CountOIDCUsersForProvider counts the users with an account of the provider
// key names, or zero when that provider is not configured.
func (s *Store) CountOIDCUsersForProvider(ctx context.Context, providerKey string) (int, error) {
	o := s.oidcProvider(providerKey)
	if o == nil {
		return 0, nil
	}
	var count int
	err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT user_id) FROM user_identities WHERE issuer = ANY($1)`,
		oidcIssuerSpellings(o.cfg.IssuerURL)).Scan(&count)
	return count, err
}

// OIDCProviderUsage is one configured provider's user count.
type OIDCProviderUsage struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Users int    `json:"users"`
}

// ListOIDCProviderUsage lists each configured provider with its user count,
// main first.
func (s *Store) ListOIDCProviderUsage(ctx context.Context) ([]OIDCProviderUsage, error) {
	providers := s.OIDCProviders()
	usage := make([]OIDCProviderUsage, 0, len(providers))
	for _, provider := range providers {
		count, err := s.CountOIDCUsersForProvider(ctx, provider.Key)
		if err != nil {
			return nil, err
		}
		usage = append(usage, OIDCProviderUsage{Key: provider.Key, Name: provider.Name, Users: count})
	}
	return usage, nil
}

// ListConnectedAccounts returns the user's linked provider accounts, newest
// first. An account of the provider configured now takes the provider's display
// name; an old configuration's issuer is all that is known of it.
func (s *Store) ListConnectedAccounts(ctx context.Context, userID uuid.UUID) ([]ConnectedAccount, error) {
	issuers := s.oidcIssuers()
	rows, err := s.pool.Query(ctx, `SELECT id, issuer, email, username, created_at, issuer = ANY($2)
		FROM user_identities WHERE user_id = $1 ORDER BY created_at DESC, id`, userID, issuers)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ConnectedAccount, error) {
		var a ConnectedAccount
		var issuer string
		if err := row.Scan(&a.ID, &issuer, &a.Email, &a.Username, &a.ConnectedAt, &a.Current); err != nil {
			return ConnectedAccount{}, err
		}
		a.Provider = issuer
		if a.Current {
			if o := s.oidcProviderForIssuer(issuer); o != nil {
				a.Provider = o.cfg.Name
				a.ProviderKey = o.key
			}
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
// other sessions that single sign-on may have started and the user's trust in
// every browser. It refuses the removal that would leave no way to sign in.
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
		var managedEmail bool
		err := tx.QueryRow(ctx, `DELETE FROM user_identities WHERE id = $1 AND user_id = $2
			RETURNING id, issuer, email, username, created_at, manages_email`, identityID, userID).
			Scan(&out.ID, &issuer, &out.Email, &out.Username, &out.ConnectedAt, &managedEmail)
		if errors.Is(err, pgx.ErrNoRows) {
			return ConnectedAccount{}, ErrConnectedAccountNotFound
		}
		if err != nil {
			return ConnectedAccount{}, err
		}
		way, err := s.hasSignInWay(ctx, tx, userID)
		if err != nil {
			return ConnectedAccount{}, err
		}
		if !way {
			return ConnectedAccount{}, ErrLastSignInWay
		}
		// A second step replaces the method, so only a password rules single
		// sign-on out. A trusted-browser session goes too because the trust that
		// let it skip that step ends below.
		if _, err := tx.Exec(ctx, `DELETE FROM admin_sessions
			WHERE user_id = $1 AND id <> $2 AND method <> 'password'`, userID, keepSessionID); err != nil {
			return ConnectedAccount{}, err
		}
		if err := endTrust(ctx, tx, userID); err != nil {
			return ConnectedAccount{}, err
		}
		out.Provider = issuer
		out.Current = slices.Contains(s.oidcIssuers(), issuer)
		if out.Current {
			if o := s.oidcProviderForIssuer(issuer); o != nil {
				out.Provider = o.cfg.Name
				out.ProviderKey = o.key
			}
		}
		if managedEmail {
			if _, err := tx.Exec(ctx, `UPDATE users SET email_managed_by = NULL, updated_at = now() WHERE id = $1`, userID); err != nil {
				return ConnectedAccount{}, err
			}
		}
		if s.emailJobs != nil {
			if _, err := s.emailJobs.InsertTx(ctx, tx, OIDCDisconnectedMailArgs{UserID: userID, Provider: out.Provider, Email: out.AccountName()}, nil); err != nil {
				return ConnectedAccount{}, err
			}
		}
		return out, nil
	})
}

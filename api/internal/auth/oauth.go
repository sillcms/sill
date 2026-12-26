package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

const (
	OAuthAccessLifetime  = 15 * time.Minute
	OAuthRefreshLifetime = 30 * 24 * time.Hour
	OAuthCodeLifetime    = 5 * time.Minute
)

type OAuthGrant struct {
	AccessToken  string
	RefreshToken string
	Scopes       []string
	ExpiresIn    int
}

type OAuthClientGrant struct {
	ClientID string   `json:"client_id"`
	Name     string   `json:"name"`
	Scopes   []string `json:"scopes"`
}

func (s *Store) ListOAuthGrants(ctx context.Context, userID uuid.UUID) ([]OAuthClientGrant, error) {
	rows, err := s.pool.Query(ctx, `SELECT c.client_id, c.name, array_agg(DISTINCT scope ORDER BY scope)
		FROM oauth_clients c JOIN oauth_refresh_tokens t ON t.client_id = c.client_id
		CROSS JOIN LATERAL unnest(t.scopes) scope
		WHERE t.user_id = $1 AND t.used_at IS NULL AND t.expires_at > now()
		GROUP BY c.client_id, c.name ORDER BY c.name, c.client_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grants := make([]OAuthClientGrant, 0)
	for rows.Next() {
		var grant OAuthClientGrant
		if err := rows.Scan(&grant.ClientID, &grant.Name, &grant.Scopes); err != nil {
			return nil, err
		}
		grants = append(grants, grant)
	}
	return grants, rows.Err()
}

// RevokeOAuthGrant ends an app's access, an unused sign-in code included. It
// locks the user's row first, as revokeSignIns does and for the same reason.
func (s *Store) RevokeOAuthGrant(ctx context.Context, userID uuid.UUID, clientID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
			return err
		}
		codes, err := tx.Exec(ctx, `DELETE FROM oauth_authorization_codes WHERE user_id = $1 AND client_id = $2`, userID, clientID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM oauth_access_tokens WHERE user_id = $1 AND client_id = $2`, userID, clientID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM oauth_refresh_tokens WHERE user_id = $1 AND client_id = $2`, userID, clientID)
		if err != nil {
			return err
		}
		if tag.RowsAffected()+codes.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) ResolveOAuthToken(ctx context.Context, plaintext string) (*User, error) {
	hash := sha256.Sum256([]byte(plaintext))
	var u User
	var scopes []string
	err := s.pool.QueryRow(ctx, `SELECT u.id, u.email, u.name, `+RoleColumn("u.role")+`, u.created_at, u.updated_at, NOT u.can_publish, t.scopes, c.name, t.family_id
		FROM oauth_access_tokens t JOIN users u ON u.id = t.user_id JOIN oauth_clients c ON c.client_id = t.client_id
		WHERE t.token_hash = $1 AND t.expires_at > now() AND u.deactivated_at IS NULL`, hash[:]).
		Scan(&u.ID, &u.Email, &u.Name, u.ScanRole(), &u.CreatedAt, &u.UpdatedAt, &u.PublishingWithdrawn, &scopes, &u.Agent, &u.OAuthFamilyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	u.Scopes, err = scopeSet(scopes)
	return &u, err
}

// CreateAuthorizationCode issues a code for user, whose browser session
// sessionID approved the request.
func (s *Store) CreateAuthorizationCode(ctx context.Context, user *User, sessionID uuid.UUID, clientID, redirectURI string, scopes []string, challenge string) (string, error) {
	if err := s.ValidateOAuthRequest(ctx, user, clientID, redirectURI, scopes, challenge); err != nil {
		return "", err
	}
	code, err := oauthSecret()
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(code))
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := holdSignIns(ctx, tx, user.ID, Credential{SessionID: sessionID}); err != nil {
			return err
		}
		if err := checkOAuthApprovalTx(ctx, tx, user.ID, scopes); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO oauth_authorization_codes
			(code_hash, client_id, user_id, redirect_uri, scopes, code_challenge, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, hash[:], clientID, user.ID, redirectURI, scopes, challenge, time.Now().Add(OAuthCodeLifetime))
		return err
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

func (s *Store) BeginOAuthAuthorization(ctx context.Context, user *User, sessionID uuid.UUID, clientID, redirectURI string, scopes []string, challenge string) (string, error) {
	csrf, err := oauthSecret()
	if err != nil {
		return "", err
	}
	if err := s.ValidateOAuthRequest(ctx, user, clientID, redirectURI, scopes, challenge); err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(csrf))
	if _, err := s.pool.Exec(ctx, `DELETE FROM oauth_authorization_states WHERE expires_at <= now()`); err != nil {
		return "", err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO oauth_authorization_states
		(state_hash, client_id, user_id, session_id, redirect_uri, scopes, code_challenge, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, hash[:], clientID, user.ID, sessionID, redirectURI, scopes, challenge, time.Now().Add(OAuthCodeLifetime))
	return csrf, mapErr(err)
}

func (s *Store) ConsumeOAuthState(ctx context.Context, user *User, sessionID uuid.UUID, clientID, redirectURI string, scopes []string, challenge, csrf string) error {
	if user == nil {
		return ErrInvalidToken
	}
	hash := sha256.Sum256([]byte(csrf))
	tag, err := s.pool.Exec(ctx, `DELETE FROM oauth_authorization_states
		WHERE state_hash = $1 AND client_id = $2 AND user_id = $3 AND session_id = $4 AND redirect_uri = $5
			AND scopes = $6 AND code_challenge = $7 AND expires_at > now()`, hash[:], clientID, user.ID, sessionID, redirectURI, scopes, challenge)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidToken
	}
	return nil
}

func (s *Store) OAuthClientName(ctx context.Context, clientID string) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, `SELECT name FROM oauth_clients WHERE client_id = $1`, clientID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrInvalidToken
	}
	return name, err
}

func (s *Store) ValidateOAuthRequest(ctx context.Context, user *User, clientID, redirectURI string, scopes []string, challenge string) error {
	if user == nil || !validPKCEValue(challenge) {
		return ErrInvalidToken
	}
	var allowedRedirects []string
	if err := s.pool.QueryRow(ctx, `SELECT redirect_uris FROM oauth_clients WHERE client_id = $1`, clientID).Scan(&allowedRedirects); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidToken
		}
		return err
	}
	if !contains(allowedRedirects, redirectURI) {
		return ErrInvalidToken
	}
	return validateOAuthScopes(user, scopes)
}

func validateOAuthScopes(user *User, scopes []string) error {
	requested, err := scopeSet(scopes)
	if err != nil {
		return err
	}
	for capability := range requested {
		if !user.Has(capability) {
			return ErrInvalidToken
		}
	}
	return nil
}

// checkOAuthApprovalTx checks the scopes against the role as it is under its
// lock. holdSignIns has already locked the user, so this follows the order of
// a role save: the person, then their role.
func checkOAuthApprovalTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, scopes []string) error {
	var role Role
	if err := tx.QueryRow(ctx, `SELECT role FROM users WHERE id = $1`, userID).Scan(&role); errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidToken
	} else if err != nil {
		return err
	}
	if _, err := holdRole(ctx, tx, role, ""); err != nil {
		return err
	}
	now, err := ActiveUserTx(ctx, tx, &userID)
	if err != nil {
		return err
	}
	if now == nil {
		return ErrInvalidToken
	}
	return validateOAuthScopes(now, scopes)
}

func (s *Store) ExchangeAuthorizationCode(ctx context.Context, code, clientID, redirectURI, verifier string) (OAuthGrant, error) {
	if !validPKCEValue(verifier) {
		return OAuthGrant{}, ErrInvalidToken
	}
	hash := sha256.Sum256([]byte(code))
	type exchangeResult struct {
		grant    OAuthGrant
		rejected bool
	}
	result, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (exchangeResult, error) {
		familyID := uuid.New()
		var userID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT user_id FROM oauth_authorization_codes WHERE code_hash = $1`, hash[:]).Scan(&userID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return exchangeResult{}, err
		}
		if err == nil {
			if err := holdSignIns(ctx, tx, userID, Credential{}); err != nil {
				return exchangeResult{}, err
			}
		}
		var scopes []string
		var challenge string
		err = tx.QueryRow(ctx, `UPDATE oauth_authorization_codes SET used_at = now(), family_id = $4
			WHERE code_hash = $1 AND client_id = $2 AND redirect_uri = $3 AND expires_at > now() AND used_at IS NULL
			RETURNING user_id, scopes, code_challenge`, hash[:], clientID, redirectURI, familyID).Scan(&userID, &scopes, &challenge)
		if errors.Is(err, pgx.ErrNoRows) {
			// OAuth 2.1: a replayed code revokes every token already issued from it.
			var issued *uuid.UUID
			err := tx.QueryRow(ctx, `SELECT family_id FROM oauth_authorization_codes
				WHERE code_hash = $1 AND used_at IS NOT NULL`, hash[:]).Scan(&issued)
			if errors.Is(err, pgx.ErrNoRows) {
				return exchangeResult{}, ErrInvalidToken
			}
			if err != nil {
				return exchangeResult{}, err
			}
			if issued != nil {
				err = revokeOAuthFamily(ctx, tx, *issued)
			}
			return exchangeResult{rejected: true}, err
		}
		if err != nil {
			return exchangeResult{}, err
		}
		computed := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(computed[:]) != challenge {
			return exchangeResult{rejected: true}, nil
		}
		grant, err := issueOAuthGrant(ctx, tx, userID, clientID, familyID, scopes)
		return exchangeResult{grant: grant}, err
	})
	if err != nil {
		return OAuthGrant{}, err
	}
	if result.rejected {
		return OAuthGrant{}, ErrInvalidToken
	}
	return result.grant, nil
}

func (s *Store) RotateRefreshToken(ctx context.Context, refreshToken, clientID string) (OAuthGrant, error) {
	hash := sha256.Sum256([]byte(refreshToken))
	type rotateResult struct {
		grant  OAuthGrant
		reused bool
	}
	result, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (rotateResult, error) {
		var familyID, userID uuid.UUID
		var scopes []string
		var usedAt *time.Time
		err := tx.QueryRow(ctx, `SELECT family_id, user_id FROM oauth_refresh_tokens
			WHERE token_hash = $1 AND client_id = $2 AND expires_at > now()`, hash[:], clientID).Scan(&familyID, &userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return rotateResult{}, ErrInvalidToken
		}
		if err != nil {
			return rotateResult{}, err
		}
		if err := holdSignIns(ctx, tx, userID, Credential{}); err != nil {
			return rotateResult{}, err
		}
		if err := lockOAuthFamily(ctx, tx, familyID); err != nil {
			return rotateResult{}, err
		}
		err = tx.QueryRow(ctx, `SELECT user_id, scopes, used_at FROM oauth_refresh_tokens
			WHERE token_hash = $1 AND client_id = $2 AND expires_at > now() FOR UPDATE`, hash[:], clientID).
			Scan(&userID, &scopes, &usedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return rotateResult{}, ErrInvalidToken
		}
		if err != nil {
			return rotateResult{}, err
		}
		if usedAt != nil {
			return rotateResult{reused: true}, revokeOAuthFamily(ctx, tx, familyID)
		}
		if _, err := tx.Exec(ctx, `UPDATE oauth_refresh_tokens SET used_at = now() WHERE token_hash = $1`, hash[:]); err != nil {
			return rotateResult{}, err
		}
		grant, err := issueOAuthGrant(ctx, tx, userID, clientID, familyID, scopes)
		return rotateResult{grant: grant}, err
	})
	if err != nil {
		return OAuthGrant{}, err
	}
	if result.reused {
		return OAuthGrant{}, ErrInvalidToken
	}
	return result.grant, nil
}

// lockOAuthFamily serializes rotation and revocation within one token family
// until the transaction ends. Without it, a revocation's statements cannot see
// the successor tokens of a rotation that commits while they run.
func lockOAuthFamily(ctx context.Context, tx pgx.Tx, familyID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('oauth_family:' || $1::text, 0))`, familyID)
	return err
}

func revokeOAuthFamily(ctx context.Context, tx pgx.Tx, familyID uuid.UUID) error {
	if err := lockOAuthFamily(ctx, tx, familyID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM oauth_access_tokens WHERE family_id = $1`, familyID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE oauth_refresh_tokens SET used_at = COALESCE(used_at, now()) WHERE family_id = $1`, familyID)
	return err
}

func issueOAuthGrant(ctx context.Context, tx pgx.Tx, userID uuid.UUID, clientID string, familyID uuid.UUID, scopes []string) (OAuthGrant, error) {
	access, err := oauthSecret()
	if err != nil {
		return OAuthGrant{}, err
	}
	refresh, err := oauthSecret()
	if err != nil {
		return OAuthGrant{}, err
	}
	accessHash := sha256.Sum256([]byte(access))
	refreshHash := sha256.Sum256([]byte(refresh))
	if _, err := tx.Exec(ctx, `INSERT INTO oauth_access_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, accessHash[:], familyID, userID, clientID, scopes, time.Now().Add(OAuthAccessLifetime)); err != nil {
		return OAuthGrant{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO oauth_refresh_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, refreshHash[:], familyID, userID, clientID, scopes, time.Now().Add(OAuthRefreshLifetime)); err != nil {
		return OAuthGrant{}, err
	}
	return OAuthGrant{AccessToken: access, RefreshToken: refresh, Scopes: scopes, ExpiresIn: int(OAuthAccessLifetime.Seconds())}, nil
}

func scopeSet(scopes []string) (map[Capability]bool, error) {
	known := RoleCapabilities[RoleAdministrator]
	set := make(map[Capability]bool, len(scopes))
	for _, name := range scopes {
		capability := Capability(name)
		if !known[capability] {
			return nil, ValidationError{Msg: "unsupported scope", Field: "scope"}
		}
		set[capability] = true
	}
	return set, nil
}

func oauthSecret() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value[:]), nil
}

func validPKCEValue(value string) bool {
	return len(value) >= 43 && len(value) <= 128 && !strings.ContainsAny(value, " ")
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

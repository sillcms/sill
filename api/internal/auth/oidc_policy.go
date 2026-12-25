package auth

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

const maxOIDCAllowedDomains = 100

// OIDCPolicy decides who may sign in with the OpenID Connect provider.
type OIDCPolicy struct {
	// AllowedDomains limits sign-in to these email domains; empty allows any.
	AllowedDomains []string `json:"allowed_domains"`
	// DefaultRole is given to accounts created at their first sign-in.
	DefaultRole Role `json:"default_role"`
	// InviteOnly lets only existing accounts sign in; none are created.
	InviteOnly bool `json:"invite_only"`
	// LinkVerifiedEmail lets a verified provider email sign in to an
	// existing account with the same email the first time. Administrators are
	// left out.
	LinkVerifiedEmail bool      `json:"link_verified_email"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// GetOIDCPolicy reads the single sign-on policy.
func (s *Store) GetOIDCPolicy(ctx context.Context) (OIDCPolicy, error) {
	var p OIDCPolicy
	var role string
	err := s.pool.QueryRow(ctx, `SELECT allowed_domains, default_role, invite_only, link_verified_email, updated_at
		FROM oidc_policy WHERE id`).Scan(&p.AllowedDomains, &role, &p.InviteOnly, &p.LinkVerifiedEmail, &p.UpdatedAt)
	p.DefaultRole = Role(role)
	return p, err
}

// PutOIDCPolicy replaces the single sign-on policy. Domains are lowercased and
// deduplicated. The default role may not be administrator, so a domain rule
// can never hand out full control. Invalid input is a ValidationError.
func (s *Store) PutOIDCPolicy(ctx context.Context, in OIDCPolicy) (OIDCPolicy, error) {
	domains := make([]string, 0, len(in.AllowedDomains))
	for _, d := range in.AllowedDomains {
		d = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(d), "@")))
		if d == "" {
			continue
		}
		if !validEmailDomain(d) {
			return OIDCPolicy{}, ValidationError{Msg: "allowed_domains entries must be domain names such as example.com", Field: "allowed_domains"}
		}
		if !slices.Contains(domains, d) {
			domains = append(domains, d)
		}
	}
	if len(domains) > maxOIDCAllowedDomains {
		return OIDCPolicy{}, ValidationError{Msg: "allowed_domains may list at most 100 domains", Field: "allowed_domains"}
	}
	if in.DefaultRole == "" || in.DefaultRole == RoleAdministrator {
		return OIDCPolicy{}, ValidationError{Msg: "default_role must be editor, author, contributor or a custom role", Field: "default_role"}
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (OIDCPolicy, error) {
		if _, err := holdRole(ctx, tx, in.DefaultRole, "default_role"); err != nil {
			return OIDCPolicy{}, err
		}
		var p OIDCPolicy
		var role string
		err := tx.QueryRow(ctx, `UPDATE oidc_policy
			SET allowed_domains = $1, default_role = $2, invite_only = $3, link_verified_email = $4, updated_at = now()
			WHERE id
			RETURNING allowed_domains, default_role, invite_only, link_verified_email, updated_at`,
			domains, string(in.DefaultRole), in.InviteOnly, in.LinkVerifiedEmail).
			Scan(&p.AllowedDomains, &role, &p.InviteOnly, &p.LinkVerifiedEmail, &p.UpdatedAt)
		p.DefaultRole = Role(role)
		return p, err
	})
}

// validEmailDomain accepts a lowercase DNS name with at least one dot.
func validEmailDomain(d string) bool {
	if len(d) > 253 || !strings.Contains(d, ".") {
		return false
	}
	for label := range strings.SplitSeq(d, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

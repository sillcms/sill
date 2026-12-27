// Package previews manages share links: unguessable URLs that show an entry's
// working copy, unpublished draft included, to someone without an admin
// account. A link belongs to one entry, or to a release and then shows each of
// its entries as pinned. It expires, can be turned off, and counts how often it
// was opened.
package previews

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

// TokenPrefix starts every share-link token.
const TokenPrefix = "pv_"

const (
	// DefaultLifetime is how long a link lasts when no expiry is given.
	DefaultLifetime = 7 * 24 * time.Hour
	// MaxLifetime bounds how far ahead an expiry may be set.
	MaxLifetime = 30 * 24 * time.Hour
)

var (
	// ErrNotFound is returned for an unknown link or token.
	ErrNotFound = db.NotFound("preview link not found")
	// ErrExpired is returned by Open for a link that expired or was turned off.
	ErrExpired = errors.New("preview link has expired")
)

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to.
func (e ValidationError) ValidationField() string { return e.Field }

// Link is a share link as the admin sees it. The token is never stored, so it
// is not part of a Link.
type Link struct {
	ID uuid.UUID `json:"id"`
	// EntryID is set for a link to one entry, ReleaseID for a link to a release.
	EntryID      *uuid.UUID `json:"entry_id"`
	ReleaseID    *uuid.UUID `json:"release_id,omitempty"`
	CreatedBy    *uuid.UUID `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	OpenCount    int        `json:"open_count"`
	LastOpenedAt *time.Time `json:"last_opened_at"`
	RevokedAt    *time.Time `json:"revoked_at"`
	// Status is active, expired or revoked, or suspended while the user or
	// credential that made the link may not share what it shows, which keeps it
	// from opening. Only a list reports suspended.
	Status string `json:"status"`

	creatorScopes []string
}

const linkCols = `id, entry_id, release_id, created_by, created_at, expires_at, open_count, last_opened_at, revoked_at, creator_scopes,
	CASE WHEN revoked_at IS NOT NULL THEN 'revoked' WHEN expires_at <= now() THEN 'expired' ELSE 'active' END`

// credentialWorks holds while the personal API token or OAuth grant recorded
// on a link still authenticates. $1 is the API token maximum age in
// microseconds, or 0 for none, as in auth.Store.ResolveToken. An OAuth access
// token may expire or rotate: the grant is its refresh-token family.
const credentialWorks = `(creator_api_token_id IS NULL OR EXISTS (
		SELECT 1 FROM api_tokens t
		WHERE t.id = creator_api_token_id AND (t.expires_at IS NULL OR t.expires_at > now())
			AND ($1::bigint = 0 OR t.created_at > now() - $1::bigint * interval '1 microsecond')))
	AND (creator_oauth_family_id IS NULL OR EXISTS (
		SELECT 1 FROM oauth_refresh_tokens r
		WHERE r.family_id = creator_oauth_family_id AND r.used_at IS NULL AND r.expires_at > now()))`

const listLinkCols = `id, entry_id, release_id, created_by, created_at, expires_at, open_count, last_opened_at, revoked_at, creator_scopes,
	CASE WHEN revoked_at IS NOT NULL THEN 'revoked' WHEN expires_at <= now() THEN 'expired'
		WHEN NOT (` + credentialWorks + `) THEN 'suspended' ELSE 'active' END`

func scanLink(row pgx.Row) (Link, error) {
	var l Link
	err := row.Scan(&l.ID, &l.EntryID, &l.ReleaseID, &l.CreatedBy, &l.CreatedAt, &l.ExpiresAt, &l.OpenCount, &l.LastOpenedAt, &l.RevokedAt, &l.creatorScopes, &l.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

type Store struct {
	pool *pgxpool.Pool
	// MaxTokenLifetime is the oldest age a personal API token may reach and
	// still authenticate; zero means created_at does not limit it.
	MaxTokenLifetime time.Duration
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// Create makes a link to the entry and returns it with its plaintext token,
// which cannot be read again. A nil expiresAt means DefaultLifetime from now;
// one in the past or beyond MaxLifetime is a ValidationError. The link keeps the
// scopes of the token creator uses, if any, and never shows more than they
// allow. It also keeps the personal token or OAuth grant creator uses, if any,
// and ends when that credential does. The caller checks that creator may see
// the entry.
func (s *Store) Create(ctx context.Context, entryID uuid.UUID, creator *auth.User, expiresAt *time.Time) (Link, string, error) {
	link, token, err := s.create(ctx, "entry_id", entryID, creator, expiresAt)
	if db.SQLState(err) == "23503" {
		return Link{}, "", db.NotFound("entry not found")
	}
	return link, token, err
}

// CreateForRelease makes a link to the release, with the same lifetime rules
// as Create. The caller checks that creator may preview every entry in it.
func (s *Store) CreateForRelease(ctx context.Context, releaseID uuid.UUID, creator *auth.User, expiresAt *time.Time) (Link, string, error) {
	link, token, err := s.create(ctx, "release_id", releaseID, creator, expiresAt)
	if db.SQLState(err) == "23503" {
		return Link{}, "", db.NotFound("release not found")
	}
	return link, token, err
}

// create inserts a link to the row targetID in the column target, which is one
// of the two fixed column names below, never input.
func (s *Store) create(ctx context.Context, target string, targetID uuid.UUID, creator *auth.User, expiresAt *time.Time) (Link, string, error) {
	if target != "entry_id" && target != "release_id" {
		return Link{}, "", errors.New("unknown preview link target")
	}
	now := time.Now()
	expiry := now.Add(DefaultLifetime)
	if expiresAt != nil {
		if !expiresAt.After(now) {
			return Link{}, "", ValidationError{Msg: "expires_at must be in the future", Field: "expires_at"}
		}
		if expiresAt.After(now.Add(MaxLifetime)) {
			return Link{}, "", ValidationError{Msg: "expires_at must be at most 30 days ahead", Field: "expires_at"}
		}
		expiry = *expiresAt
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Link{}, "", err
	}
	token := TokenPrefix + hex.EncodeToString(random[:])
	id, err := db.NewID()
	if err != nil {
		return Link{}, "", err
	}
	var scopes []string
	if creator.Scopes != nil {
		scopes = []string{}
		for scope, granted := range creator.Scopes {
			if granted {
				scopes = append(scopes, string(scope))
			}
		}
	}
	link, err := scanLink(s.pool.QueryRow(ctx, `INSERT INTO preview_links (id, `+target+`, token_hash, created_by, expires_at, creator_scopes, creator_api_token_id, creator_oauth_family_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+linkCols,
		id, targetID, hashToken(token), creator.ID, expiry, scopes, creator.APITokenID, creator.OAuthFamilyID))
	return link, token, err
}

// List returns the entry's links, newest first, at most limit of them. opens
// says whether a link made by the given user still opens.
func (s *Store) List(ctx context.Context, entryID uuid.UUID, limit int, opens func(creator *auth.User) bool) ([]Link, error) {
	return s.list(ctx, opens, `SELECT `+listLinkCols+` FROM preview_links
		WHERE entry_id = $2 ORDER BY created_at DESC, id DESC LIMIT $3`, s.MaxTokenLifetime.Microseconds(), entryID, limit)
}

// ListForRelease is List for the release's links, skipping offset after the
// newest first order. A non-nil only restricts it to links that user created.
func (s *Store) ListForRelease(ctx context.Context, releaseID uuid.UUID, limit, offset int, only *uuid.UUID, opens func(creator *auth.User) bool) ([]Link, error) {
	return s.list(ctx, opens, `SELECT `+listLinkCols+` FROM preview_links
		WHERE release_id = $2 AND ($4::uuid IS NULL OR created_by = $4) ORDER BY created_at DESC, id DESC LIMIT $3 OFFSET $5`, s.MaxTokenLifetime.Microseconds(), releaseID, limit, only, offset)
}

func (s *Store) list(ctx context.Context, opens func(creator *auth.User) bool, sql string, args ...any) ([]Link, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	links, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Link, error) { return scanLink(row) })
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for _, l := range links {
		if l.CreatedBy != nil {
			ids = append(ids, *l.CreatedBy)
		}
	}
	rows, err = s.pool.Query(ctx, `SELECT id, `+auth.RoleColumn("users.role")+`, NOT can_publish FROM users WHERE id = ANY($1) AND deactivated_at IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	creators := map[uuid.UUID]auth.User{}
	var u auth.User
	if _, err := pgx.ForEachRow(rows, []any{&u.ID, u.ScanRole(), &u.PublishingWithdrawn}, func() error {
		creators[u.ID] = u
		return nil
	}); err != nil {
		return nil, err
	}
	for i, l := range links {
		var creator *auth.User
		if l.CreatedBy != nil {
			if u, ok := creators[*l.CreatedBy]; ok {
				u.Scopes = auth.StoredScopes(l.creatorScopes)
				creator = &u
			}
		}
		if l.Status == "active" && !opens(creator) {
			links[i].Status = "suspended"
		}
	}
	return links, nil
}

// RevokeForRelease turns the release's link off and returns it, as Revoke does
// for an entry. A non-nil only restricts it to links that user created.
// ErrNotFound means the release has no such link.
func (s *Store) RevokeForRelease(ctx context.Context, releaseID, linkID uuid.UUID, only *uuid.UUID) (Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `UPDATE preview_links SET revoked_at = COALESCE(revoked_at, now())
		WHERE id = $1 AND release_id = $2 AND ($3::uuid IS NULL OR created_by = $3) RETURNING `+linkCols, linkID, releaseID, only))
}

// Revoke turns the entry's link off and returns it. Turning off a link that is
// already off keeps its first revoked_at. ErrNotFound means the entry has no
// such link.
func (s *Store) Revoke(ctx context.Context, entryID, linkID uuid.UUID) (Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `UPDATE preview_links SET revoked_at = COALESCE(revoked_at, now())
		WHERE id = $1 AND entry_id = $2 RETURNING `+linkCols, linkID, entryID))
}

// Target is what a share link shows: one entry, or every entry in a release.
type Target struct {
	EntryID   *uuid.UUID
	ReleaseID *uuid.UUID
	// Creator is the user who made the link, with the rights they have now
	// narrowed by the scopes the link was made with, or nil once they are
	// deactivated or deleted.
	Creator *auth.User
}

// Open counts one visit through the token's link and returns what it shows. It
// returns ErrExpired for a link that expired, was turned off or whose recorded
// credential no longer works, and ErrNotFound for a token no link has.
func (s *Store) Open(ctx context.Context, token string) (Target, error) {
	if !strings.HasPrefix(token, TokenPrefix) {
		return Target{}, ErrNotFound
	}
	hash := hashToken(token)
	var t Target
	var creator *uuid.UUID
	var user auth.User
	var scopes []string
	err := s.pool.QueryRow(ctx, `WITH opened AS (
			UPDATE preview_links SET open_count = open_count + 1, last_opened_at = now()
			WHERE token_hash = $2 AND revoked_at IS NULL AND expires_at > now() AND (`+credentialWorks+`)
			RETURNING entry_id, release_id, created_by, creator_scopes)
		SELECT o.entry_id, o.release_id, u.id, `+auth.RoleColumn("u.role")+`, COALESCE(NOT u.can_publish, false), o.creator_scopes
		FROM opened o LEFT JOIN users u ON u.id = o.created_by AND u.deactivated_at IS NULL`, s.MaxTokenLifetime.Microseconds(), hash).
		Scan(&t.EntryID, &t.ReleaseID, &creator, user.ScanRole(), &user.PublishingWithdrawn, &scopes)
	if err == nil && creator != nil {
		user.ID, user.Scopes = *creator, auth.StoredScopes(scopes)
		t.Creator = &user
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return t, err
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM preview_links WHERE token_hash = $1)`, hash).Scan(&exists); err != nil {
		return Target{}, err
	}
	if exists {
		return Target{}, ErrExpired
	}
	return Target{}, ErrNotFound
}

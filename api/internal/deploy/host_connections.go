package deploy

import (
	"context"
	"crypto/sha256"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/sealing"
)

// ErrNoHostConnection is returned when no publishing host is connected.
var ErrNoHostConnection = db.NotFound("no publishing host is connected")

// ErrHostConnectionExists refuses a second connection in this version.
var ErrHostConnectionExists = db.Conflict("a publishing host is already connected")

// ErrHostConnectionChanged refuses a write when the connection it was checked
// against changed before the write.
var ErrHostConnectionChanged = db.Conflict("the publishing host connection changed since it was read")

// ErrHostKeyUnreadable is returned when the saved token no longer opens, as
// after a restore under another session encryption key.
var ErrHostKeyUnreadable = errors.New("host connection token cannot be unsealed")

// HostConnection is the admin view of a publishing-host connection. Key is
// only ever "saved" or "unreadable"; the token itself never leaves the store.
type HostConnection struct {
	ID        uuid.UUID `json:"id"`
	Kind      string    `json:"kind"`
	Label     string    `json:"label"`
	Key       string    `json:"key"`
	Version   string    `json:"version"`
	AccountID string    `json:"account_id"`
	Project   string    `json:"project"`
	// ProductionBranch and FirstPublishDone are publish bookkeeping; the branch
	// is read again from the host before an upload because it can change there.
	ProductionBranch  string     `json:"-"`
	FirstPublishDone  bool       `json:"first_publish_done"`
	ProjectID         string     `json:"project_id"`
	Address           string     `json:"address"`
	TeamID            string     `json:"team_id"`
	AutoPublish       bool       `json:"auto_publish"`
	Enabled           bool       `json:"enabled"`
	Restored          bool       `json:"restored"`
	KeyUnreadable     bool       `json:"-"`
	LastPublishedAt   *time.Time `json:"last_published_at"`
	LastFailedAt      *time.Time `json:"last_failed_at"`
	LastFailureReason string     `json:"last_failure_reason"`
	Revision          int        `json:"-"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// HostConnectionInput is the connection metadata that remains after the host
// accepted the token. CreatedBy is nil for a caller since deleted.
type HostConnectionInput struct {
	Kind             string
	Label            string
	AccountID        string
	Project          string
	ProductionBranch string
	ProjectID        string
	Address          string
	TeamID           string
	CreatedBy        uuid.UUID
}

// HostConnectionStore keeps the one host connection and seals its token.
type HostConnectionStore struct {
	pool   *pgxpool.Pool
	sealer *sealing.Sealer
}

// NewHostConnectionStore derives the token sealing key from the session
// encryption key with a label of its own.
func NewHostConnectionStore(pool *pgxpool.Pool, key string) (*HostConnectionStore, error) {
	if key == "" {
		return nil, errors.New("empty host connection encryption key")
	}
	sum := sha256.Sum256([]byte("sill/host-connection-token/v1\x00" + key))
	sealer, err := sealing.New(sum[:])
	if err != nil {
		return nil, err
	}
	return &HostConnectionStore{pool: pool, sealer: sealer}, nil
}

func (s *HostConnectionStore) seal(id uuid.UUID, token string) ([]byte, error) {
	sealed, err := s.sealer.Seal(token, sha256.Sum256(id[:]))
	return []byte(sealed), err
}

func (s *HostConnectionStore) open(id uuid.UUID, sealed []byte) (string, error) {
	return s.sealer.Open(string(sealed), sha256.Sum256(id[:]))
}

const hostConnectionColumns = `id, kind, label, account_id, project, production_branch, project_id, address, team_id,
	auto_publish, first_publish_done, enabled, restored, key_unreadable, last_published_at, last_failed_at, last_failure_reason, revision, created_at, updated_at`

// hostConnectionVersion makes the opaque API version from the row identity and
// revision. ParseHostConnectionVersion is the only reader of its shape.
func hostConnectionVersion(id uuid.UUID, revision int) string {
	return id.String() + ":" + strconv.Itoa(revision)
}

// ParseHostConnectionVersion reads one version previously returned on a
// connection. It reports false for every other shape; callers treat the value
// as opaque.
func ParseHostConnectionVersion(version string) (uuid.UUID, int, bool) {
	idText, revisionText, found := strings.Cut(version, ":")
	if !found || strings.Contains(revisionText, ":") || len(revisionText) == 0 || revisionText[0] == '0' {
		return uuid.Nil, 0, false
	}
	id, err := uuid.Parse(idText)
	if err != nil {
		return uuid.Nil, 0, false
	}
	for i := range len(revisionText) {
		if revisionText[i] < '0' || revisionText[i] > '9' {
			return uuid.Nil, 0, false
		}
	}
	revision, err := strconv.Atoi(revisionText)
	if err != nil {
		return uuid.Nil, 0, false
	}
	return id, revision, true
}

func scanHostConnection(row pgx.Row) (HostConnection, error) {
	var c HostConnection
	err := row.Scan(&c.ID, &c.Kind, &c.Label, &c.AccountID, &c.Project, &c.ProductionBranch, &c.ProjectID, &c.Address, &c.TeamID,
		&c.AutoPublish, &c.FirstPublishDone, &c.Enabled, &c.Restored, &c.KeyUnreadable, &c.LastPublishedAt, &c.LastFailedAt, &c.LastFailureReason, &c.Revision, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNoHostConnection
	}
	if err == nil {
		c.Key = "saved"
		if c.KeyUnreadable {
			c.Key = "unreadable"
		}
		c.Version = hostConnectionVersion(c.ID, c.Revision)
	}
	return c, err
}

// Connection returns the stored connection without its token.
func (s *HostConnectionStore) Connection(ctx context.Context) (HostConnection, error) {
	return scanHostConnection(s.pool.QueryRow(ctx, `SELECT `+hostConnectionColumns+` FROM host_connections ORDER BY created_at, id LIMIT 1`))
}

// Connect stores the first connection after its token has passed the host's
// own check. The plaintext token is never returned by any store method.
func (s *HostConnectionStore) Connect(ctx context.Context, in HostConnectionInput, token string) (HostConnection, error) {
	if in.Kind != "cloudflare" {
		return HostConnection{}, ValidationError{Msg: "kind must be cloudflare", Field: "kind"}
	}
	if token == "" {
		return HostConnection{}, ValidationError{Msg: "key is required", Field: "key"}
	}
	if !ValidCloudflareIdentifier(in.AccountID) {
		return HostConnection{}, ValidationError{Msg: "account id is not identifier-shaped", Field: "account_id"}
	}
	if !ValidCloudflareProjectName(in.Project) {
		return HostConnection{}, ValidationError{Msg: "project is not identifier-shaped", Field: "project"}
	}
	id, err := db.NewID()
	if err != nil {
		return HostConnection{}, err
	}
	sealed, err := s.seal(id, token)
	if err != nil {
		return HostConnection{}, err
	}
	if in.Label == "" {
		in.Label = "Cloudflare Pages"
	}
	var createdBy *uuid.UUID
	if in.CreatedBy != uuid.Nil {
		createdBy = &in.CreatedBy
	}
	tag, err := s.pool.Exec(ctx, `INSERT INTO host_connections
		(id, kind, label, token_sealed, account_id, project, production_branch, project_id, address, team_id, created_by)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11
		WHERE NOT EXISTS (SELECT 1 FROM host_connections)`,
		id, in.Kind, in.Label, sealed, in.AccountID, in.Project, in.ProductionBranch, in.ProjectID, in.Address, in.TeamID, createdBy)
	if db.Constraint(err) == "host_connections_singleton" {
		return HostConnection{}, ErrHostConnectionExists
	}
	if err != nil {
		return HostConnection{}, err
	}
	if tag.RowsAffected() == 0 {
		return HostConnection{}, ErrHostConnectionExists
	}
	return scanHostConnection(s.pool.QueryRow(ctx, `SELECT `+hostConnectionColumns+` FROM host_connections WHERE id = $1`, id))
}

// CredentialsForPublish returns the stored token for one publish. queuedFor is
// the connection a publish by hand was queued for; it gets credentials while
// that connection is enabled and not restored, and ErrHostConnectionChanged when
// another connection, or none, is stored. A nil queuedFor is an automatic
// publish, which has no credentials until the connection's automatic publishing
// switch is on.
func (s *HostConnectionStore) CredentialsForPublish(ctx context.Context, queuedFor *uuid.UUID) (HostCredentials, error) {
	stored, err := s.storedCredentials(ctx)
	if queuedFor != nil && (errors.Is(err, ErrNoHostConnection) || err == nil && stored.creds.ConnectionID != *queuedFor) {
		return HostCredentials{}, ErrHostConnectionChanged
	}
	if err != nil {
		return HostCredentials{}, err
	}
	if !stored.enabled || stored.restored || (queuedFor == nil && !stored.autoPublish) {
		return HostCredentials{}, ErrNoHostConnection
	}
	token, err := s.openStoredToken(ctx, stored)
	if err != nil {
		return HostCredentials{}, err
	}
	stored.creds.Token = token
	return stored.creds, nil
}

// CredentialsForCheck returns the stored token for an administrative retest,
// whether publishing is enabled or not.
func (s *HostConnectionStore) CredentialsForCheck(ctx context.Context) (HostCredentials, error) {
	stored, err := s.storedCredentials(ctx)
	if err != nil {
		return HostCredentials{}, err
	}
	token, err := s.openStoredToken(ctx, stored)
	if err != nil {
		return HostCredentials{}, err
	}
	stored.creds.Token = token
	return stored.creds, nil
}

type storedHostCredentials struct {
	creds       HostCredentials
	sealed      []byte
	enabled     bool
	restored    bool
	autoPublish bool
}

func (s *HostConnectionStore) storedCredentials(ctx context.Context) (storedHostCredentials, error) {
	var stored storedHostCredentials
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT id, token_sealed, account_id, project, project_id, enabled, restored, auto_publish
		FROM host_connections ORDER BY created_at, id LIMIT 1`).Scan(&id, &stored.sealed, &stored.creds.AccountID, &stored.creds.Project, &stored.creds.ProjectID, &stored.enabled, &stored.restored, &stored.autoPublish)
	if errors.Is(err, pgx.ErrNoRows) {
		return stored, ErrNoHostConnection
	}
	if err != nil {
		return stored, err
	}
	stored.creds.ConnectionID = id
	stored.creds.ConnectionRestored = stored.restored
	return stored, nil
}

func (s *HostConnectionStore) openStoredToken(ctx context.Context, stored storedHostCredentials) (string, error) {
	token, err := s.open(stored.creds.ConnectionID, stored.sealed)
	if err == nil {
		return token, nil
	}
	if _, err := s.pool.Exec(ctx, `UPDATE host_connections SET enabled = false, auto_publish = false, key_unreadable = true,
		revision = revision + 1, updated_at = now()
		WHERE id = $1 AND token_sealed = $2 AND NOT key_unreadable`, stored.creds.ConnectionID, stored.sealed); err != nil {
		return "", err
	}
	return "", ErrHostKeyUnreadable
}

// ReplaceToken seals a replacement token over the stored one. The caller has
// already checked the replacement with the host. id and restored must be the
// connection that check belonged to.
func (s *HostConnectionStore) ReplaceToken(ctx context.Context, id uuid.UUID, revision int, restored bool, token string) error {
	if token == "" {
		return ValidationError{Msg: "key is required", Field: "key"}
	}
	sealed, err := s.seal(id, token)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE host_connections SET token_sealed = $1, key_unreadable = false,
		enabled = CASE WHEN key_unreadable AND NOT restored THEN true ELSE enabled END,
		auto_publish = CASE WHEN key_unreadable THEN false ELSE auto_publish END,
		revision = revision + 1, updated_at = now()
		WHERE id = $2 AND revision = $3 AND restored = $4`, sealed, id, revision, restored)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrHostConnectionChanged
	}
	return nil
}

// RecordPublishSuccess records a successful upload on the connection it
// used, including one that finished after publishing was turned off. The
// first manual one turns automatic publishing on only while the connection is
// still enabled and unrestored; later ones leave the operator's setting
// unchanged. Only turning the switch on changes the version an administrator
// is writing against; other upload bookkeeping does not.
func (s *HostConnectionStore) RecordPublishSuccess(ctx context.Context, id uuid.UUID, restored bool, manual bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE host_connections SET last_published_at = now(),
		first_publish_done = true,
		auto_publish = CASE WHEN $3 AND NOT first_publish_done AND enabled AND NOT restored THEN true ELSE auto_publish END,
		revision = revision + CASE WHEN $3 AND NOT first_publish_done AND enabled AND NOT restored AND NOT auto_publish THEN 1 ELSE 0 END,
		updated_at = now()
		WHERE id = $1 AND restored = $2`, id, restored, manual)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrHostConnectionChanged
	}
	return nil
}

// RecordPublishFailure records the fixed reason an upload through this
// connection failed. A later success does not erase it: the times say which
// outcome is newer.
func (s *HostConnectionStore) RecordPublishFailure(ctx context.Context, id uuid.UUID, restored bool, reason string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE host_connections SET last_failed_at = now(), last_failure_reason = $3, updated_at = now()
		WHERE id = $1 AND restored = $2`, id, restored, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrHostConnectionChanged
	}
	return nil
}

// UpdateSettings changes automatic publishing and the enabled safety switch on
// the connection the caller checked. Enabling after a restore clears the
// restored mark; disabling also turns automatic publishing off.
func (s *HostConnectionStore) UpdateSettings(ctx context.Context, id uuid.UUID, revision int, restored bool, autoPublish, enabled bool) (HostConnection, error) {
	if !enabled {
		autoPublish = false
	}
	tag, err := s.pool.Exec(ctx, `UPDATE host_connections SET auto_publish = $1, enabled = $2,
		restored = CASE WHEN $2 THEN false ELSE restored END, revision = revision + 1, updated_at = now()
		WHERE id = $3 AND revision = $4 AND restored = $5 AND (NOT $1 OR first_publish_done)`, autoPublish, enabled, id, revision, restored)
	if err != nil {
		return HostConnection{}, err
	}
	if tag.RowsAffected() == 0 {
		var sameConnection bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM host_connections WHERE id = $1 AND revision = $2 AND restored = $3)`, id, revision, restored).Scan(&sameConnection); err != nil {
			return HostConnection{}, err
		}
		if sameConnection && autoPublish {
			return HostConnection{}, ValidationError{Msg: "automatic publishing needs a successful manual publish first", Field: "auto_publish"}
		}
		return HostConnection{}, ErrHostConnectionChanged
	}
	return scanHostConnection(s.pool.QueryRow(ctx, `SELECT `+hostConnectionColumns+` FROM host_connections WHERE id = $1`, id))
}

// Disconnect deletes the connection and its sealed token. id and restored must
// be the connection the caller decided to delete.
func (s *HostConnectionStore) Disconnect(ctx context.Context, id uuid.UUID, revision int, restored bool) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM host_connections WHERE id = $1 AND revision = $2 AND restored = $3`, id, revision, restored)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrHostConnectionChanged
	}
	return nil
}

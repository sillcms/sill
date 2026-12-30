package deploy

import (
	"context"
	"crypto/sha256"
	"errors"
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

// HostConnection is the admin view of a publishing-host connection. Key is
// only ever the constant "saved"; the token itself never leaves the store.
type HostConnection struct {
	ID          uuid.UUID `json:"id"`
	Kind        string    `json:"kind"`
	Label       string    `json:"label"`
	Key         string    `json:"key"`
	AccountID   string    `json:"account_id"`
	Project     string    `json:"project"`
	ProjectID   string    `json:"project_id"`
	Address     string    `json:"address"`
	TeamID      string    `json:"team_id"`
	AutoPublish bool      `json:"auto_publish"`
	Enabled     bool      `json:"enabled"`
	Restored    bool      `json:"restored"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// HostConnectionInput is the connection metadata that remains after the host
// accepted the token. CreatedBy is nil for a caller since deleted.
type HostConnectionInput struct {
	Kind      string
	Label     string
	AccountID string
	Project   string
	ProjectID string
	Address   string
	TeamID    string
	CreatedBy uuid.UUID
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

const hostConnectionColumns = `id, kind, label, account_id, project, project_id, address, team_id,
	auto_publish, enabled, restored, created_at, updated_at`

func scanHostConnection(row pgx.Row) (HostConnection, error) {
	var c HostConnection
	err := row.Scan(&c.ID, &c.Kind, &c.Label, &c.AccountID, &c.Project, &c.ProjectID, &c.Address, &c.TeamID,
		&c.AutoPublish, &c.Enabled, &c.Restored, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNoHostConnection
	}
	if err == nil {
		c.Key = "saved"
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
		(id, kind, label, token_sealed, account_id, project, project_id, address, team_id, created_by)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
		WHERE NOT EXISTS (SELECT 1 FROM host_connections)`,
		id, in.Kind, in.Label, sealed, in.AccountID, in.Project, in.ProjectID, in.Address, in.TeamID, createdBy)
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

// CredentialsForPublish returns the stored token for one publish. Automatic
// publishes have no credentials until the connection's automatic publishing
// switch is on; a manual publish always does.
func (s *HostConnectionStore) CredentialsForPublish(ctx context.Context, manual bool) (HostCredentials, error) {
	creds, enabled, restored, autoPublish, err := s.storedCredentials(ctx)
	if err != nil {
		return creds, err
	}
	if !enabled || restored || (!manual && !autoPublish) {
		return HostCredentials{}, ErrNoHostConnection
	}
	return creds, nil
}

// CredentialsForCheck returns the stored token for an administrative retest,
// whether publishing is enabled or not.
func (s *HostConnectionStore) CredentialsForCheck(ctx context.Context) (HostCredentials, error) {
	creds, _, _, _, err := s.storedCredentials(ctx)
	return creds, err
}

func (s *HostConnectionStore) storedCredentials(ctx context.Context) (HostCredentials, bool, bool, bool, error) {
	var id uuid.UUID
	var sealed []byte
	var creds HostCredentials
	var enabled, restored, autoPublish bool
	err := s.pool.QueryRow(ctx, `SELECT id, token_sealed, account_id, project, enabled, restored, auto_publish
		FROM host_connections ORDER BY created_at, id LIMIT 1`).Scan(&id, &sealed, &creds.AccountID, &creds.Project, &enabled, &restored, &autoPublish)
	if errors.Is(err, pgx.ErrNoRows) {
		return creds, false, false, false, ErrNoHostConnection
	}
	if err != nil {
		return creds, false, false, false, err
	}
	token, err := s.open(id, sealed)
	if err != nil {
		if _, err := s.pool.Exec(ctx, `UPDATE host_connections SET enabled = false, auto_publish = false, updated_at = now() WHERE id = $1`, id); err != nil {
			return creds, false, false, false, err
		}
		return creds, false, false, false, errors.New("host connection token cannot be unsealed")
	}
	creds.Token = token
	return creds, enabled, restored, autoPublish, nil
}

// ReplaceToken seals a replacement token over the stored one. The caller has
// already checked the replacement with the host.
func (s *HostConnectionStore) ReplaceToken(ctx context.Context, token string) error {
	if token == "" {
		return ValidationError{Msg: "key is required", Field: "key"}
	}
	connection, err := s.Connection(ctx)
	if err != nil {
		return err
	}
	sealed, err := s.seal(connection.ID, token)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE host_connections SET token_sealed = $2, updated_at = now() WHERE id = $1`, connection.ID, sealed)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNoHostConnection
	}
	return nil
}

// RecordManualPublish records a successful manual publish. The first
// one turns automatic publishing on; later ones leave the operator's setting
// unchanged. It never re-enables a disabled or restored connection.
func (s *HostConnectionStore) RecordManualPublish(ctx context.Context) error {
	tag, err := s.pool.Exec(ctx, `UPDATE host_connections SET first_publish_done = true,
		auto_publish = CASE WHEN first_publish_done THEN auto_publish ELSE true END, updated_at = now()
		WHERE enabled AND NOT restored`)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNoHostConnection
	}
	return nil
}

// UpdateSettings changes automatic publishing and the enabled safety switch.
// Enabling after a restore clears the restored mark; disabling also turns
// automatic publishing off.
func (s *HostConnectionStore) UpdateSettings(ctx context.Context, autoPublish, enabled bool) (HostConnection, error) {
	if !enabled {
		autoPublish = false
	}
	tag, err := s.pool.Exec(ctx, `UPDATE host_connections SET auto_publish = $1, enabled = $2,
		restored = CASE WHEN $2 THEN false ELSE restored END, updated_at = now()`, autoPublish, enabled)
	if err != nil {
		return HostConnection{}, err
	}
	if tag.RowsAffected() == 0 {
		return HostConnection{}, ErrNoHostConnection
	}
	return s.Connection(ctx)
}

// Disconnect deletes the connection and its sealed token.
func (s *HostConnectionStore) Disconnect(ctx context.Context) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM host_connections`)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNoHostConnection
	}
	return nil
}

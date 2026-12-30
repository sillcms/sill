package deploy

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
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
	sealer *auth.Sealer
}

// NewHostConnectionStore derives the token sealing key from the session
// encryption key with a label of its own.
func NewHostConnectionStore(pool *pgxpool.Pool, key string) (*HostConnectionStore, error) {
	if key == "" {
		return nil, errors.New("empty host connection encryption key")
	}
	sum := sha256.Sum256([]byte("sill/host-connection-token/v1\x00" + key))
	sealer, err := auth.NewSealer(sum[:])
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
	if !validCloudflareIdentifier(in.AccountID) {
		return HostConnection{}, ValidationError{Msg: "account id is not identifier-shaped", Field: "account_id"}
	}
	if !cloudflareProjectName.MatchString(in.Project) {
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
	if err != nil {
		return HostConnection{}, err
	}
	if tag.RowsAffected() == 0 {
		return HostConnection{}, ErrHostConnectionExists
	}
	return scanHostConnection(s.pool.QueryRow(ctx, `SELECT `+hostConnectionColumns+` FROM host_connections WHERE id = $1`, id))
}

// Credentials returns the publishable connection's unsealed token for code
// inside the server. A disabled or restored connection has none.
func (s *HostConnectionStore) Credentials(ctx context.Context) (HostCredentials, error) {
	var id uuid.UUID
	var sealed []byte
	var creds HostCredentials
	var enabled, restored bool
	err := s.pool.QueryRow(ctx, `SELECT id, token_sealed, account_id, project, enabled, restored
		FROM host_connections ORDER BY created_at, id LIMIT 1`).Scan(&id, &sealed, &creds.AccountID, &creds.Project, &enabled, &restored)
	if errors.Is(err, pgx.ErrNoRows) {
		return creds, ErrNoHostConnection
	}
	if err != nil {
		return creds, err
	}
	if !enabled || restored {
		return creds, ErrNoHostConnection
	}
	token, err := s.open(id, sealed)
	if err != nil {
		return creds, errors.New("host connection token cannot be unsealed")
	}
	creds.Token = token
	return creds, nil
}

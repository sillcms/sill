// Package monitoring keeps the one stored monitoring-service connection and
// synchronizes it to every API server.
package monitoring

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/logging"
	"gocms/api/internal/sealing"
)

// ErrNoConnection is returned when no monitoring service is connected.
var ErrNoConnection = db.NotFound("no monitoring service is connected")

// ErrConnectionExists refuses a second connection.
var ErrConnectionExists = db.Conflict("a monitoring service is already connected")

// ErrConnectionChanged refuses a write when the connection it was checked
// against changed before the write.
var ErrConnectionChanged = db.Conflict("the monitoring connection changed since it was read")

// ErrKeyUnreadable is returned when the saved key no longer opens.
var ErrKeyUnreadable = errors.New("monitoring connection key cannot be unsealed")

// ValidationError describes input the caller can fix.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string           { return e.Msg }
func (e ValidationError) ValidationField() string { return e.Field }

// Connection is the admin view of the stored connection. Key is only ever
// "saved" or "unreadable"; the key itself never leaves the store.
type Connection struct {
	ID         uuid.UUID `json:"id"`
	Label      string    `json:"label"`
	Address    string    `json:"address"`
	HeaderName string    `json:"header_name"`
	Key        string    `json:"key"`
	Logs       bool      `json:"logs"`
	Metrics    bool      `json:"metrics"`
	Enabled    bool      `json:"enabled"`
	Restored   bool      `json:"restored"`
	Version    uuid.UUID `json:"version"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Input is a connection checked with the service before it is stored.
type Input struct {
	Label      string
	Address    string
	HeaderName string
	Key        logging.Secret
	Logs       bool
	Metrics    bool
}

// Credentials is the stored connection with its key open for an export.
type Credentials struct {
	Connection Connection
	Key        logging.Secret
}

// Store keeps the one monitoring connection and seals its key.
type Store struct {
	pool         *pgxpool.Pool
	sealer       *sealing.Sealer
	allowPrivate bool
}

// NewStore derives the key sealing key from the session encryption key with a
// label of its own.
func NewStore(pool *pgxpool.Pool, key string, allowPrivate bool) (*Store, error) {
	if key == "" {
		return nil, errors.New("empty monitoring connection encryption key")
	}
	sum := sha256.Sum256([]byte("sill/monitoring-connection-key/v1\x00" + key))
	sealer, err := sealing.New(sum[:])
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool, sealer: sealer, allowPrivate: allowPrivate}, nil
}

func (s *Store) seal(id uuid.UUID, key logging.Secret) ([]byte, error) {
	sealed, err := s.sealer.Seal(string(key), sha256.Sum256(id[:]))
	return []byte(sealed), err
}

func (s *Store) open(id uuid.UUID, sealed []byte) (logging.Secret, error) {
	key, err := s.sealer.Open(string(sealed), sha256.Sum256(id[:]))
	if err != nil {
		return "", err
	}
	return logging.Secret(key), nil
}

const connectionColumns = `id, label, address, header_name, logs, metrics, enabled, restored, version, created_at, updated_at`

type connectionRow struct {
	connection Connection
	sealed     []byte
}

func scanConnectionRow(row pgx.Row) (connectionRow, error) {
	var r connectionRow
	err := row.Scan(&r.connection.ID, &r.connection.Label, &r.connection.Address, &r.connection.HeaderName,
		&r.connection.Logs, &r.connection.Metrics, &r.connection.Enabled, &r.connection.Restored,
		&r.connection.Version, &r.connection.CreatedAt, &r.connection.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNoConnection
	}
	return r, err
}

func scanConnection(row pgx.Row) (Connection, error) {
	r, err := scanConnectionRow(row)
	if err != nil {
		return r.connection, err
	}
	r.connection.Key = "saved"
	return r.connection, nil
}

// Connection returns the stored connection without its key.
func (s *Store) Connection(ctx context.Context) (Connection, error) {
	connection, err := scanConnection(s.pool.QueryRow(ctx, `SELECT `+connectionColumns+` FROM monitoring_connections LIMIT 1`))
	if err != nil {
		return connection, err
	}
	sealed, err := s.sealedKey(ctx, connection.ID)
	if err != nil {
		return connection, err
	}
	if _, err := s.open(connection.ID, sealed); err != nil {
		connection.Key = "unreadable"
	}
	return connection, nil
}

func (s *Store) sealedKey(ctx context.Context, id uuid.UUID) ([]byte, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT key_sealed FROM monitoring_connections WHERE id = $1`, id).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoConnection
	}
	return sealed, err
}

// Credentials returns the stored key for an export.
func (s *Store) Credentials(ctx context.Context) (Credentials, error) {
	var credentials Credentials
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT `+connectionColumns+`, key_sealed FROM monitoring_connections LIMIT 1`).Scan(
		&credentials.Connection.ID, &credentials.Connection.Label, &credentials.Connection.Address, &credentials.Connection.HeaderName,
		&credentials.Connection.Logs, &credentials.Connection.Metrics, &credentials.Connection.Enabled, &credentials.Connection.Restored,
		&credentials.Connection.Version, &credentials.Connection.CreatedAt, &credentials.Connection.UpdatedAt, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return credentials, ErrNoConnection
	}
	if err != nil {
		return credentials, err
	}
	key, err := s.open(credentials.Connection.ID, sealed)
	if err != nil {
		return credentials, ErrKeyUnreadable
	}
	credentials.Key = key
	credentials.Connection.Key = "saved"
	return credentials, nil
}

// ValidateDetails checks every input field except the key under this store's
// private-address setting.
func (s *Store) ValidateDetails(in Input) (Input, error) {
	return ValidateDetails(in, s.allowPrivate)
}

// Connect stores the first connection after its key has passed the service's
// check. The plaintext key is never returned by any store method.
func (s *Store) Connect(ctx context.Context, in Input, createdBy uuid.UUID) (Connection, error) {
	in, err := validateInput(in, s.allowPrivate)
	if err != nil {
		return Connection{}, err
	}
	id, err := db.NewID()
	if err != nil {
		return Connection{}, err
	}
	sealed, err := s.seal(id, in.Key)
	if err != nil {
		return Connection{}, err
	}
	var creator *uuid.UUID
	if createdBy != uuid.Nil {
		creator = &createdBy
	}
	stored, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Connection, error) {
		tag, err := tx.Exec(ctx, `INSERT INTO monitoring_connections
			(id, label, address, header_name, key_sealed, logs, metrics, created_by)
			SELECT $1, $2, $3, $4, $5, $6, $7, $8
			WHERE NOT EXISTS (SELECT 1 FROM monitoring_connections)`,
			id, in.Label, in.Address, in.HeaderName, sealed, in.Logs, in.Metrics, creator)
		if db.Constraint(err) == "monitoring_connections_singleton" {
			return Connection{}, ErrConnectionExists
		}
		if err != nil {
			return Connection{}, err
		}
		if tag.RowsAffected() == 0 {
			return Connection{}, ErrConnectionExists
		}
		if err := notify(ctx, tx); err != nil {
			return Connection{}, err
		}
		return scanConnection(tx.QueryRow(ctx, `SELECT `+connectionColumns+` FROM monitoring_connections WHERE id = $1`, id))
	})
	return stored, err
}

// Replace stores a checked replacement over the connection the caller read.
// A successful check means the replacement is on, including after a restore.
func (s *Store) Replace(ctx context.Context, id, version uuid.UUID, in Input) (Connection, error) {
	in, err := validateInput(in, s.allowPrivate)
	if err != nil {
		return Connection{}, err
	}
	sealed, err := s.seal(id, in.Key)
	if err != nil {
		return Connection{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Connection, error) {
		tag, err := tx.Exec(ctx, `UPDATE monitoring_connections SET label = $1, address = $2, header_name = $3,
			key_sealed = $4, logs = $5, metrics = $6, enabled = true, restored = false,
			version = gen_random_uuid(), updated_at = now()
			WHERE id = $7 AND version = $8`, in.Label, in.Address, in.HeaderName, sealed, in.Logs, in.Metrics, id, version)
		if err != nil {
			return Connection{}, err
		}
		if tag.RowsAffected() == 0 {
			return Connection{}, ErrConnectionChanged
		}
		if err := notify(ctx, tx); err != nil {
			return Connection{}, err
		}
		return scanConnection(tx.QueryRow(ctx, `SELECT `+connectionColumns+` FROM monitoring_connections WHERE id = $1`, id))
	})
}

// Delete removes the connection the caller read and returns it for the audit
// row. Its sealed key goes with it.
func (s *Store) Delete(ctx context.Context, id, version uuid.UUID) (Connection, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Connection, error) {
		removed, err := scanConnection(tx.QueryRow(ctx, `DELETE FROM monitoring_connections WHERE id = $1 AND version = $2 RETURNING `+connectionColumns, id, version))
		if errors.Is(err, ErrNoConnection) {
			return Connection{}, ErrConnectionChanged
		}
		if err != nil {
			return Connection{}, err
		}
		if err := notify(ctx, tx); err != nil {
			return Connection{}, err
		}
		return removed, nil
	})
}

// Settings is a partial change to the stored connection. Nil fields stay as
// they are.
type Settings struct {
	Label   *string
	Logs    *bool
	Metrics *bool
	Enabled *bool
}

// Update changes settings on the connection the caller read. Turning it on
// after a restore clears the restored mark; the check with the service happens
// before Update is called.
func (s *Store) Update(ctx context.Context, id, version uuid.UUID, settings Settings) (Connection, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Connection, error) {
		current, err := scanConnection(tx.QueryRow(ctx, `SELECT `+connectionColumns+` FROM monitoring_connections WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return Connection{}, err
		}
		if current.Version != version {
			return Connection{}, ErrConnectionChanged
		}
		label, logs, metrics, enabled := current.Label, current.Logs, current.Metrics, current.Enabled
		if settings.Label != nil {
			label, err = validateLabel(*settings.Label)
			if err != nil {
				return Connection{}, err
			}
		}
		if settings.Logs != nil {
			logs = *settings.Logs
		}
		if settings.Metrics != nil {
			metrics = *settings.Metrics
		}
		if settings.Enabled != nil {
			enabled = *settings.Enabled
		}
		if !logs && !metrics {
			return Connection{}, ValidationError{Msg: "logs or metrics must be on", Field: "logs"}
		}
		if _, err := tx.Exec(ctx, `UPDATE monitoring_connections SET label = $1, logs = $2, metrics = $3, enabled = $4,
			restored = CASE WHEN $4 THEN false ELSE restored END, version = gen_random_uuid(), updated_at = now()
			WHERE id = $5`, label, logs, metrics, enabled, id); err != nil {
			return Connection{}, err
		}
		if err := notify(ctx, tx); err != nil {
			return Connection{}, err
		}
		return scanConnection(tx.QueryRow(ctx, `SELECT `+connectionColumns+` FROM monitoring_connections WHERE id = $1`, id))
	})
}

func notify(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify('monitoring_connection', '')`)
	return err
}

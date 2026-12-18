package adminevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// NotifyChannel carries admin invalidation events across API instances.
const NotifyChannel = "admin_events"

const maxNotifyPayloadBytes = 7000 // PostgreSQL limits NOTIFY payloads to 8000 bytes.

// Execer is satisfied by *pgxpool.Pool and pgx.Tx. Calling Publish on a pgx.Tx
// defers delivery until the transaction commits and drops it on rollback.
type Execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// Publish sends ev on NotifyChannel through ex. A nil ex is a no-op so stores
// work without an event bus in isolated unit tests.
func Publish(ctx context.Context, ex Execer, ev Event) error {
	return PublishChannel(ctx, ex, NotifyChannel, ev)
}

// PublishChannel sends ev on channel through ex.
func PublishChannel(ctx context.Context, ex Execer, channel string, ev Event) error {
	if ex == nil {
		return nil
	}
	if channel == "" {
		channel = NotifyChannel
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal admin event: %w", err)
	}
	if len(payload) > maxNotifyPayloadBytes {
		return errors.New("admin event payload exceeds notify limit")
	}
	if _, err := ex.Exec(ctx, `SELECT pg_notify($1, $2)`, channel, string(payload)); err != nil {
		return fmt.Errorf("notify admin event: %w", err)
	}
	return nil
}

// Listener subscribes to the PostgreSQL admin event channel and forwards each
// message to Hub.
type Listener struct {
	Pool     *pgxpool.Pool
	Hub      *Hub
	Channel  string
	OnError  func(error)
	OnListen func()
}

// Run listens until ctx is cancelled, reconnecting after a dropped database
// connection.
func (l *Listener) Run(ctx context.Context) error {
	if l.Pool == nil || l.Hub == nil {
		return nil
	}
	for {
		err := l.runOnce(ctx)
		if ctx.Err() != nil {
			return err
		}
		if err != nil && l.OnError != nil {
			l.OnError(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (l *Listener) runOnce(ctx context.Context) error {
	channel := l.Channel
	if channel == "" {
		channel = NotifyChannel
	}
	conn, err := l.Pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire admin event listener conn: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `LISTEN `+pgx.Identifier{channel}.Sanitize()); err != nil {
		return fmt.Errorf("listen %s: %w", channel, err)
	}
	if l.OnListen != nil {
		l.OnListen()
	}

	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var ev Event
		if err := json.Unmarshal([]byte(n.Payload), &ev); err != nil {
			continue
		}
		l.Hub.Broadcast(ev)
	}
}

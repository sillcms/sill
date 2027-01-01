package monitoring

import (
	"context"
	"errors"
	"net"
	"net/http"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/botauth"
	"gocms/api/internal/logging"
)

// Follower keeps one server's exporters on the stored connection. It hears the
// write transaction's NOTIFY and checks the version often enough to recover a
// missed one.
type Follower struct {
	Store         *Store
	Monitor       *logging.Monitor
	Transport     http.RoundTripper
	CheckInterval time.Duration

	applied uuid.UUID
	loaded  bool
}

func NewFollower(store *Store, monitor *logging.Monitor, transport http.RoundTripper) *Follower {
	if transport == nil {
		transport = ExportTransport(false)
	}
	return &Follower{Store: store, Monitor: monitor, Transport: transport, CheckInterval: 30 * time.Second}
}

// ExportTransport is the base transport for a stored connection. It uses no
// proxy. Without allowPrivate it refuses every non-public address when it
// dials; with it only the cloud metadata addresses stay refused.
func ExportTransport(allowPrivate bool) http.RoundTripper {
	if !allowPrivate {
		return botauth.PublicHTTPClient(10 * time.Second).Transport
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   metadataRefusingControl,
	}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func metadataRefusingControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if metadataAddress(host) {
		return errors.New("host resolves to a cloud metadata address")
	}
	return nil
}

// Run listens until ctx is cancelled. A database or key read failure keeps the
// exporters that run now; it is retried at the check interval without logging
// in a loop.
func (f *Follower) Run(ctx context.Context) error {
	if f == nil || f.Store == nil || f.Monitor == nil {
		return nil
	}
	for {
		err := f.runOnce(ctx)
		if ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (f *Follower) runOnce(ctx context.Context) error {
	conn, err := f.Store.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `LISTEN `+pgx.Identifier{"monitoring_connection"}.Sanitize()); err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, _ = conn.Exec(cleanup, `UNLISTEN `+pgx.Identifier{"monitoring_connection"}.Sanitize())
	}()

	_ = f.sync(ctx)
	interval := f.CheckInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	nextCheck := time.Now().Add(interval)
	for {
		wait, cancel := context.WithTimeout(ctx, time.Second)
		notification, err := conn.Conn().WaitForNotification(wait)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				if time.Now().After(nextCheck) {
					_ = f.sync(ctx)
					nextCheck = time.Now().Add(interval)
				}
				continue
			}
			return err
		}
		if notification != nil {
			_ = f.sync(ctx)
			nextCheck = time.Now().Add(interval)
		}
	}
}

func (f *Follower) sync(ctx context.Context) error {
	credentials, err := f.Store.Credentials(ctx)
	if errors.Is(err, ErrNoConnection) {
		if f.loaded && f.applied == uuid.Nil {
			return nil
		}
		if err := f.Monitor.Swap(ctx, nil); err != nil {
			return err
		}
		f.applied = uuid.Nil
		f.loaded = true
		return nil
	}
	// A connection that is off stops here even when its key can't be read, as
	// after restoring a copy from a server with another key.
	if err != nil && (!errors.Is(err, ErrKeyUnreadable) || credentials.Connection.Enabled) {
		return err
	}
	if f.loaded && f.applied == credentials.Connection.Version {
		return nil
	}
	var config *logging.ExporterConfig
	if credentials.Connection.Enabled {
		config = &logging.ExporterConfig{
			Address:    credentials.Connection.Address,
			HeaderName: credentials.Connection.HeaderName,
			Key:        credentials.Key,
			Logs:       credentials.Connection.Logs,
			Metrics:    credentials.Connection.Metrics,
			Transport:  f.Transport,
		}
	}
	if err := f.Monitor.Swap(ctx, config); err != nil {
		return err
	}
	f.applied = credentials.Connection.Version
	f.loaded = true
	return nil
}

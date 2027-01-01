package monitoring

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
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
	Store     *Store
	Monitor   *logging.Monitor
	Transport http.RoundTripper
	// CheckInterval is how often the version is compared; zero means 30 seconds.
	CheckInterval time.Duration

	// applied is the version this server runs, uuid.Nil for no connection, and nil
	// before the first read and during a switch.
	applied       atomic.Pointer[uuid.UUID]
	nextCheck     time.Time
	failedVersion *uuid.UUID
}

func NewFollower(store *Store, monitor *logging.Monitor, transport http.RoundTripper) *Follower {
	if transport == nil {
		transport = ExportTransport(false)
	}
	return &Follower{Store: store, Monitor: monitor, Transport: transport}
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

// Run listens until ctx is cancelled. A database failure keeps the exporters that
// run now; it is retried at the check interval without logging in a loop.
func (f *Follower) Run(ctx context.Context) error {
	if f == nil || f.Store == nil || f.Monitor == nil {
		return nil
	}
	for {
		err := f.runOnce(ctx)
		if ctx.Err() != nil {
			return err
		}
		// Without LISTEN, as behind some connection poolers, only the checks follow.
		f.syncWhenDue(ctx)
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

	f.syncNow(ctx)
	for {
		wait, cancel := context.WithTimeout(ctx, time.Second)
		notification, err := conn.Conn().WaitForNotification(wait)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				f.syncWhenDue(ctx)
				continue
			}
			return err
		}
		if notification != nil {
			f.syncNow(ctx)
		}
	}
}

func (f *Follower) syncWhenDue(ctx context.Context) {
	if !time.Now().Before(f.nextCheck) {
		f.syncNow(ctx)
	}
}

func (f *Follower) syncNow(ctx context.Context) {
	_ = f.sync(ctx)
	interval := f.CheckInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	f.nextCheck = time.Now().Add(interval)
}

// Follows reports whether this server has taken over the given version, with
// uuid.Nil for no stored connection. It says nothing about whether data is sent.
func (f *Follower) Follows(version uuid.UUID) bool {
	applied := f.applied.Load()
	return applied != nil && *applied == version
}

func (f *Follower) sync(ctx context.Context) error {
	credentials, err := f.Store.Credentials(ctx)
	if errors.Is(err, ErrNoConnection) {
		if f.Follows(uuid.Nil) {
			return nil
		}
		return f.switchTo(ctx, uuid.Nil, nil)
	}
	// An unreadable key belongs to a row this server hasn't applied, so what runs
	// now may go to a service that was replaced or switched off.
	unreadable := errors.Is(err, ErrKeyUnreadable)
	if err != nil && !unreadable {
		return err
	}
	version := credentials.Connection.Version
	if f.Follows(version) {
		return nil
	}
	var config *logging.ExporterConfig
	enabled := credentials.Connection.Enabled
	if enabled && unreadable {
		slog.WarnContext(ctx, "the stored monitoring key can't be read with this server's SESSION_ENCRYPTION_KEY; nothing is sent", "event", "monitoring.key_unreadable")
		enabled = false
	}
	if enabled {
		// The setting may have changed since the connection was stored.
		if _, err := NormalizeAddress(credentials.Connection.Address, f.Store.allowPrivate); err != nil {
			slog.WarnContext(ctx, "the stored monitoring address is not allowed by this server's settings; nothing is sent", "event", "monitoring.address_refused")
			enabled = false
		}
	}
	if enabled {
		config = &logging.ExporterConfig{
			Address:    credentials.Connection.Address,
			HeaderName: credentials.Connection.HeaderName,
			Key:        credentials.Key,
			Logs:       credentials.Connection.Logs,
			Metrics:    credentials.Connection.Metrics,
			Transport:  f.Transport,
		}
	}
	return f.switchTo(ctx, version, config)
}

func (f *Follower) switchTo(ctx context.Context, version uuid.UUID, config *logging.ExporterConfig) error {
	f.applied.Store(nil)
	if err := f.Monitor.Swap(ctx, config); err != nil {
		if f.failedVersion == nil || *f.failedVersion != version {
			slog.WarnContext(ctx, "the monitoring connection could not be applied; it will be retried", "event", "monitoring.switch_failed")
			f.failedVersion = &version
		}
		return err
	}
	f.failedVersion = nil
	f.applied.Store(&version)
	return nil
}

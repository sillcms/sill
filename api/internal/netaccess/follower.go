package netaccess

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

type Follower struct {
	attempted atomic.Bool
	after     func(time.Duration) <-chan time.Time
	pollEvery time.Duration
	// listenWithin limits connecting and LISTEN, so a database that stays silent
	// doesn't stop the regular reads.
	listenWithin time.Duration
	configured   *Rule
	store        *Store
	now          func() time.Time
	state        atomic.Pointer[State]
	// reading lets one Refresh at a time read and store, so an older read never
	// replaces a newer one.
	reading chan struct{}
}

func NewFollower(store *Store, now func() time.Time) *Follower {
	if now == nil {
		now = time.Now
	}
	return &Follower{after: time.After, pollEvery: 30 * time.Second, listenWithin: 5 * time.Second, store: store, now: now, reading: make(chan struct{}, 1)}
}

// NewConfiguredFollower follows a rule fixed in the server's configuration. It
// never reads the store: the configured rule replaces the stored one until the
// process restarts.
func NewConfiguredFollower(store *Store, now func() time.Time, rule Rule) *Follower {
	follower := NewFollower(store, now)
	configured := copyRule(rule)
	follower.configured = &configured
	return follower
}

func copyRule(rule Rule) Rule {
	// Never nil: the API answers the networks as a list.
	rule.Networks = append([]Network{}, rule.Networks...)
	if rule.Gateway.Mode == "" {
		rule.Gateway.Mode = "off"
	}
	return rule
}

// Configured reports that Current comes from the server's configuration.
func (f *Follower) Configured() bool { return f.configured != nil }

func (f *Follower) Current() (Rule, bool) {
	if f.configured != nil {
		return copyRule(*f.configured), true
	}
	s := f.state.Load()
	if s == nil {
		return Rule{}, false
	}
	return copyRule(s.Effective(f.now())), true
}

func (f *Follower) Refresh(ctx context.Context) error {
	f.attempted.Store(true)
	if f.configured != nil {
		return nil
	}
	select {
	case f.reading <- struct{}{}:
		defer func() { <-f.reading }()
	case <-ctx.Done():
		return ctx.Err()
	}
	s, err := f.store.Read(ctx)
	if err != nil {
		return err
	}
	if s.ConfirmBy != nil && !f.now().Before(*s.ConfirmBy) {
		reverted, err := f.store.Revert(ctx, s.Version)
		if errors.Is(err, ErrChanged) {
			// Somebody confirmed or saved meanwhile: follow what they stored.
			reverted, err = f.store.Read(ctx)
		}
		if err != nil {
			return err
		}
		s = reverted
	}
	f.state.Store(&s)
	return nil
}

func (f *Follower) Run(ctx context.Context) error {
	if f.configured != nil {
		<-ctx.Done()
		return ctx.Err()
	}
	warned := false
	retry := time.Second
	if f.attempted.Load() && f.state.Load() == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.after(retry):
		}
		retry *= 2
	}
	for {
		_ = f.listen(ctx, &warned) // It warned about its errors already.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		delay := f.pollEvery
		if f.state.Load() == nil {
			delay = retry
			retry = min(2*retry, 30*time.Second)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.after(delay):
		}
	}
}

func (f *Follower) listen(ctx context.Context, warned *bool) error {
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := f.Refresh(readCtx)
	cancel()
	if err != nil {
		return err
	}
	listenCtx, cancel := context.WithTimeout(ctx, f.listenWithin)
	defer cancel()
	cfg := f.store.pool.Config().ConnConfig.Copy()
	// Without a limit of its own, a silent first host would use all the time.
	// sslmode=prefer lists each host twice, and pgx gives both tries one limit.
	hosts := map[string]bool{net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))): true}
	for _, b := range cfg.Fallbacks {
		hosts[net.JoinHostPort(b.Host, strconv.Itoa(int(b.Port)))] = true
	}
	if len(hosts) > 1 {
		perHost := f.listenWithin / time.Duration(len(hosts))
		if cfg.ConnectTimeout == 0 || cfg.ConnectTimeout > perHost {
			cfg.ConnectTimeout = perHost
		}
	}
	conn, err := pgx.ConnectConfig(listenCtx, cfg)
	if err != nil {
		f.warnListener(ctx, err, warned)
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx) // A failed listener connection is discarded, never returned to the pool.
	}()
	if _, err := conn.Exec(listenCtx, `LISTEN network_access`); err != nil {
		f.warnListener(ctx, err, warned)
		return err
	}
	*warned = false
	for {
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := f.Refresh(readCtx)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-f.after(f.pollEvery):
			}
			continue
		}
		wait, cancel := context.WithTimeout(ctx, f.pollEvery)
		_, err = conn.WaitForNotification(wait)
		cancel()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	}
}

func (f *Follower) warnListener(ctx context.Context, err error, warned *bool) {
	if ctx.Err() == nil && !*warned {
		slog.WarnContext(ctx, "network access listener unavailable", "event", "netaccess.listen_failed", "err", err)
		*warned = true
	}
}

package netaccess

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

type Follower struct {
	store *Store
	now   func() time.Time
	state atomic.Pointer[State]
	// reading lets one Refresh at a time read and store, so an older read never
	// replaces a newer one.
	reading chan struct{}
}

func NewFollower(store *Store, now func() time.Time) *Follower {
	if now == nil {
		now = time.Now
	}
	return &Follower{store: store, now: now, reading: make(chan struct{}, 1)}
}

func (f *Follower) Current() (Rule, bool) {
	s := f.state.Load()
	if s == nil {
		return Rule{}, false
	}
	rule := s.Effective(f.now())
	rule.Networks = append([]Network(nil), rule.Networks...)
	return rule, true
}

func (f *Follower) Refresh(ctx context.Context) error {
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
	for {
		if err := f.listen(ctx); ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
		}
	}
}

func (f *Follower) listen(ctx context.Context) error {
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := f.Refresh(readCtx)
	cancel()
	if err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, f.store.pool.Config().ConnString())
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx) // A failed listener connection is discarded, never returned to the pool.
	}()
	if _, err := conn.Exec(ctx, `LISTEN network_access`); err != nil {
		return err
	}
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
			case <-time.After(30 * time.Second):
			}
			continue
		}
		wait, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, err = conn.WaitForNotification(wait)
		cancel()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	}
}

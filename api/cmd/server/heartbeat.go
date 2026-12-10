package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"gocms/api/internal/backups"
)

// registerHeartbeat retries while a restore holds the write fence, so a server
// started during a restore waits for it to end rather than exiting at once.
func registerHeartbeat(ctx context.Context, register func(context.Context) error, wait, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		err := register(ctx)
		if !errors.Is(err, backups.ErrFenced) || time.Now().Add(wait).After(deadline) {
			return err
		}
		slog.WarnContext(ctx, "restore in progress, waiting to start", "event", "backups.heartbeat_fenced", "retry_in", wait)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
	}
}

func heartbeatFailed(err error) {
	slog.Error("server heartbeat", "event", "backups.heartbeat_failed", "err", err)
	exit(1)
}

// stopThenForget runs every stop in order and cancels the heartbeat only if
// they all succeed. A failed stop can leave writes in flight, so its heartbeat
// row must remain until it goes stale.
func stopThenForget(ctx context.Context, stopHeartbeat func(), stops ...func(context.Context) error) {
	failed := false
	for _, stop := range stops {
		if stop(ctx) != nil {
			failed = true
		}
	}
	if !failed {
		stopHeartbeat()
	}
}

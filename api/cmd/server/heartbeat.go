package main

import (
	"context"
	"log/slog"
)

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

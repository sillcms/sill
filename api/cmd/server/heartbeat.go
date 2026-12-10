package main

import "context"

// stopThenForget runs each stop in order and only then stopHeartbeat. The
// server must count as running until it can no longer write, or a restore on
// another server could start while one of its writes is still in flight.
func stopThenForget(ctx context.Context, stopHeartbeat func(), stops ...func(context.Context) error) {
	defer stopHeartbeat()
	for _, stop := range stops {
		_ = stop(ctx) // shutting down regardless; a timed-out stop leaves nothing to retry
	}
}

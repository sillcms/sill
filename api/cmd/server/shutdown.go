package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// shutdownLimits says how long a shutdown may take from the signal on.
type shutdownLimits struct {
	total time.Duration // until the process ends, the last log flush included
	drain time.Duration // for running requests and jobs to finish
	logs  time.Duration // what total keeps free for the last log flush
}

// Docker kills a container 10 seconds after it asked it to stop. The time
// between drain and total is for what has to wait for the requests and jobs:
// the last counts, the heartbeat row and the pool.
var defaultShutdown = shutdownLimits{total: 9 * time.Second, drain: 6 * time.Second, logs: time.Second}

type stopFunc = func(context.Context) error

// shutdownSteps are the parts of the server that a shutdown ends.
type shutdownSteps struct {
	adminEvents func() // ends the open event streams, which api waits for
	api, site   stopFunc
	counts      []stopFunc // write what site counted, so they run after it
	jobs        stopFunc
	heartbeat   func() // deletes this server's row once nothing writes any more
	storage     func() // closes the page cache and the database pool, which all others use
}

// shutDown ends the server's parts, those that do not depend on each other at
// the same time, and returns how much of the total is left for the logs. A pool
// can take 15 seconds to close when the database has stopped answering, so what
// is not done in time is left to the end of the process.
func shutDown(limits shutdownLimits, s shutdownSteps) time.Duration {
	started := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), limits.drain)
		defer cancel()
		stopThenForget(ctx, s.heartbeat, atOnce(
			func(ctx context.Context) error {
				s.adminEvents()
				return s.api(ctx)
			},
			func(ctx context.Context) error {
				err := s.site(ctx)
				return errors.Join(err, atOnce(s.counts...)(ctx))
			},
			s.jobs,
		))
		s.storage()
	}()
	select {
	case <-done:
	case <-time.After(limits.total - limits.logs):
		slog.Warn("shutdown did not finish in time", "event", "server.shutdown_cut_short", "limit", limits.total)
	}
	return limits.total - time.Since(started)
}

// atOnce runs the stops at the same time and waits for all of them.
func atOnce(stops ...stopFunc) stopFunc {
	return func(ctx context.Context) error {
		errs := make([]error, len(stops))
		var wg sync.WaitGroup
		for i, stop := range stops {
			wg.Go(func() { errs[i] = stop(ctx) })
		}
		wg.Wait()
		return errors.Join(errs...)
	}
}

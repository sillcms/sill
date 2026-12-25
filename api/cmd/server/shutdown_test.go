package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// shutdownLog records when each step of a shutdown began and ended.
type shutdownLog struct {
	mu         sync.Mutex
	start      time.Time
	begin, end map[string]time.Duration
}

func newShutdownLog() *shutdownLog {
	return &shutdownLog{start: time.Now(), begin: map[string]time.Duration{}, end: map[string]time.Duration{}}
}

func (l *shutdownLog) note(times map[string]time.Duration, name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	times[name] = time.Since(l.start)
}

// step takes d and ignores its context, as a step whose work has its own limit.
func (l *shutdownLog) step(name string, d time.Duration, err error) stopFunc {
	return func(context.Context) error {
		l.note(l.begin, name)
		time.Sleep(d)
		l.note(l.end, name)
		return err
	}
}

func (l *shutdownLog) plain(name string, d time.Duration) func() {
	return func() { _ = l.step(name, d, nil)(context.Background()) }
}

func TestShutDownRunsIndependentStepsTogetherAndTheOthersInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := newShutdownLog()
		left := shutDown(defaultShutdown, shutdownSteps{
			adminEvents: log.plain("events", time.Second),
			api:         log.step("api", 3*time.Second, nil),
			site:        log.step("site", 4*time.Second, nil),
			counts:      []stopFunc{log.step("bots", time.Second, nil), log.step("hits", time.Second, nil)},
			jobs:        log.step("jobs", 5*time.Second, nil),
			heartbeat:   log.plain("heartbeat", time.Second),
			storage:     log.plain("storage", time.Second),
		})
		if took := time.Since(log.start); took != 7*time.Second || left != 2*time.Second {
			t.Errorf("shutdown took %v with %v left, want 7s and 2s", took, left)
		}
		for name, want := range map[string]time.Duration{
			"events": 0, "site": 0, "jobs": 0,
			"api":       time.Second,
			"bots":      4 * time.Second,
			"hits":      4 * time.Second,
			"heartbeat": 5 * time.Second,
			"storage":   6 * time.Second,
		} {
			if got, ok := log.begin[name]; !ok || got != want {
				t.Errorf("%s began after %v (ran: %t), want %v", name, got, ok, want)
			}
		}
	})
}

func TestShutDownSavesTheCountsOfASiteThatDoesNotDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := newShutdownLog()
		stuck := func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}
		shutDown(defaultShutdown, shutdownSteps{
			adminEvents: log.plain("events", 0),
			api:         stuck,
			site:        stuck,
			counts:      []stopFunc{log.step("hits", time.Second, nil)},
			jobs:        stuck,
			heartbeat:   log.plain("heartbeat", 0),
			storage:     log.plain("storage", 0),
		})
		if end, ok := log.end["hits"]; !ok || end > 8*time.Second {
			t.Errorf("counts saved after %v (saved: %t), want before Docker's 10s", end, ok)
		}
		if _, ok := log.begin["heartbeat"]; ok {
			t.Error("the heartbeat ended although requests and jobs were still running")
		}
		if _, ok := log.end["storage"]; !ok {
			t.Error("the pool was not closed")
		}
	})
}

// The times are those of a database that stops answering: 5 seconds for each
// last write and then 15 for the pool to give up on their connections.
func TestShutDownKeepsToItsLimitWhenTheDatabaseDoesNotAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := newShutdownLog()
		noAnswer := errors.New("no answer")
		left := shutDown(defaultShutdown, shutdownSteps{
			adminEvents: log.plain("events", 0),
			api:         log.step("api", 0, nil),
			site:        log.step("site", 0, nil),
			counts:      []stopFunc{log.step("bots", 5*time.Second, noAnswer), log.step("hits", 3*time.Second, noAnswer)},
			jobs:        log.step("jobs", 0, nil),
			heartbeat:   log.plain("heartbeat", 5*time.Second),
			storage:     log.plain("storage", 15*time.Second),
		})
		if took := time.Since(log.start); took != 8*time.Second || left != time.Second {
			t.Errorf("shutdown took %v with %v left for the logs, want 8s and 1s", took, left)
		}
		time.Sleep(time.Minute) // the steps left behind end before the test does
	})
}

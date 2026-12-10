package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"gocms/api/internal/backups"
	"gocms/api/internal/testdb"
)

func TestHeartbeatFailureExitsWithoutWaitingForLogShutdown(t *testing.T) {
	oldExit, oldShutdown := exit, shutdownLogs
	t.Cleanup(func() { exit, shutdownLogs = oldExit, oldShutdown })
	code := 0
	exit = func(status int) { code = status }
	shutdownLogs = func(context.Context) error {
		t.Error("heartbeat failure waited for log shutdown instead of terminating writers")
		return nil
	}
	heartbeatFailed(errors.New("heartbeat timed out"))
	if code != 1 {
		t.Fatalf("heartbeat failure exit code = %d, want 1", code)
	}
}

func TestStopThenForgetKeepsHeartbeatWhenShutdownFails(t *testing.T) {
	forgot := false
	reachedLastStop := false
	stopThenForget(t.Context(), func() { forgot = true },
		func(context.Context) error { return errors.New("shutdown timed out") },
		func(context.Context) error { reachedLastStop = true; return nil },
	)
	if forgot {
		t.Error("heartbeat was cancelled after a failed shutdown")
	}
	if !reachedLastStop {
		t.Error("a failed shutdown prevented the remaining stops from running")
	}
}

func TestHeartbeatStaysUntilTheServersAndJobsHaveStopped(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `DELETE FROM server_heartbeats`); err != nil {
		t.Fatal(err)
	}
	rows := func() int {
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM server_heartbeats`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	store := backups.NewStore(pool, nil, nil, backups.Config{})
	heartbeat, stopHeartbeat := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := store.Heartbeat(heartbeat, func(err error) { t.Errorf("heartbeat: %v", err) }); err != nil {
			t.Errorf("heartbeat cleanup: %v", err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for rows() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("heartbeat not recorded")
		}
		time.Sleep(20 * time.Millisecond)
	}

	var during []int
	slowStop := func(context.Context) error {
		// A heartbeat loop that had already stopped would have deleted its
		// row by now.
		time.Sleep(100 * time.Millisecond)
		during = append(during, rows())
		return nil
	}
	stopThenForget(t.Context(), stopHeartbeat, slowStop, slowStop)
	<-done
	if len(during) != 2 || during[0] != 1 || during[1] != 1 {
		t.Fatalf("heartbeat rows while stopping = %v, want [1 1]", during)
	}
	if n := rows(); n != 0 {
		t.Fatalf("heartbeat rows after shutdown = %d, want 0", n)
	}
}

package adminevents_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/testdb"
)

func TestListenerReconnectClosesOpenStreamsAndStopsListening(t *testing.T) {
	pool := testdb.Open(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	hub := adminevents.NewHub()
	t.Cleanup(hub.Close)
	sub := hub.Subscribe(uuid.New(), allowAll)

	// Its own channel, so dropping the connection below leaves any other listener
	// in this database alone.
	channel := "admin_events_" + uuid.NewString()
	listening := make(chan struct{}, 4)
	l := &adminevents.Listener{Pool: pool, Hub: hub, Channel: channel, OnListen: func() { listening <- struct{}{} }}
	done := make(chan struct{})
	go func() { defer close(done); _ = l.Run(ctx) }()
	waitListening := func() {
		t.Helper()
		select {
		case <-listening:
		case <-time.After(10 * time.Second):
			t.Fatal("listener did not subscribe")
		}
	}
	waitListening()
	select {
	case _, ok := <-sub.Events():
		t.Fatalf("the first LISTEN touched an open stream (open = %v)", ok)
	default:
	}

	tag, err := pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE datname = current_database() AND query = $1`, `LISTEN `+pgx.Identifier{channel}.Sanitize())
	if err != nil {
		t.Fatalf("drop the listener connection: %v", err)
	}
	if n := tag.RowsAffected(); n != 1 {
		t.Fatalf("dropped %d connections, want the one listener", n)
	}
	waitListening()
	select {
	case _, ok := <-sub.Events():
		if ok {
			t.Fatal("got an event, want the stream closed so its client reconciles")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an open stream was not told to reconcile after the listener reconnected")
	}
	if again := hub.Subscribe(uuid.New(), allowAll); hub.ActiveStreams() != 1 {
		t.Fatalf("active streams = %d after a new subscription, want 1", hub.ActiveStreams())
	} else {
		again.Close()
	}

	cancel()
	<-done
	idle := pool.AcquireAllIdle(context.Background())
	defer func() {
		for _, conn := range idle {
			conn.Release()
		}
	}()
	for _, conn := range idle {
		var channels int
		err := conn.QueryRow(context.Background(), `SELECT count(*) FROM pg_listening_channels()`).Scan(&channels)
		if err != nil {
			t.Fatalf("read listening channels: %v", err)
		}
		if channels != 0 {
			t.Fatalf("a pooled connection still listens on %d channels", channels)
		}
	}
}

package deploy

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/adminevents"
)

func TestRecoveryReportsTheInterruptedRunFailed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		retry *RetryRun
	}{
		{"publish", nil},
		{"retried run", &RetryRun{ID: uuid.New(), Kind: KindPublish, Summary: "Retried run 1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testPool(t)
			clearPendingWork(t, pool)
			job := staticJob(time.Now().UnixNano(), "content_changed")
			job.Args.Retry = tc.retry
			worker := NewWorker(pool, Settings{Debounce: time.Millisecond})
			interrupted, err := worker.startRun(t.Context(), job, false)
			if err != nil {
				t.Fatalf("start interrupted run: %v", err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			hub := adminevents.NewHub()
			sub := hub.Subscribe(uuid.New(), func(adminevents.Event) bool { return true })
			listening, done := make(chan struct{}), make(chan struct{})
			var listeningOnce sync.Once
			l := &adminevents.Listener{Pool: pool, Hub: hub, OnListen: func() { listeningOnce.Do(func() { close(listening) }) }}
			go func() { defer close(done); _ = l.Run(ctx) }()
			t.Cleanup(func() { cancel(); <-done })
			select {
			case <-listening:
			case <-time.After(3 * time.Second):
				t.Fatal("listener did not start listening")
			}

			if err := worker.Work(t.Context(), job); err != nil {
				t.Fatalf("recover: %v", err)
			}
			want := strconv.FormatInt(interrupted.id, 10)
			for {
				select {
				case ev := <-sub.Events():
					if ev.JobID != want {
						t.Fatalf("event %+v came before the interrupted run %s was reported", ev, want)
					}
					if ev.Type != adminevents.TypeJobChanged || ev.Kind != adminevents.JobDeploy || ev.Status != "failed" {
						t.Fatalf("event = %+v, want a failed deploy", ev)
					}
					return
				case <-time.After(3 * time.Second):
					t.Fatalf("no event for the interrupted run %s", want)
				}
			}
		})
	}
}

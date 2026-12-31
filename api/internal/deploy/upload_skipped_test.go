package deploy_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"gocms/api/internal/deploy"
)

func TestRunRecordsThatItSkippedTheUpload(t *testing.T) {
	switchOff := func(t *testing.T, b *byHand) {
		connection, err := b.connections.Connection(t.Context())
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := b.connections.UpdateSettings(t.Context(), connection.ID, connection.Version, connection.Restored, false, true); err != nil {
			t.Error(err)
		}
	}
	for _, tc := range []struct {
		name           string
		before, during func(*testing.T, *byHand)
		want           bool
	}{
		{name: "uploaded"},
		{name: "automatic publishing off", before: switchOff, want: true},
		{name: "switched off while the run went", during: switchOff, want: true},
		{name: "no host connected", before: func(t *testing.T, b *byHand) {
			connection, err := b.connections.Connection(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := b.connections.Disconnect(t.Context(), connection.ID, connection.Version, connection.Restored); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newByHand(t)
			if err := b.connections.RecordPublishSuccess(t.Context(), b.connection.ID, b.connection.Restored, true); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.during != nil {
					tc.during(t, b)
					tc.during = nil
				}
				answerProject(w, "project-id")
			}))
			t.Cleanup(server.Close)
			b.pages.Host = deploy.NewCloudflareHost(cloudflareClient(server.URL))
			if tc.before != nil {
				tc.before(t, b)
			}
			entry := uuid.New()
			if err := pgx.BeginFunc(t.Context(), b.pool, func(tx pgx.Tx) error {
				return b.notifier.PublicContentChangedTx(t.Context(), tx, []string{"entry:" + entry.String()}, deploy.Change{Kind: deploy.KindPublish, Summary: "Published"})
			}); err != nil {
				t.Fatal(err)
			}
			if err := b.worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
				t.Fatal(err)
			}
			runs, err := deploy.ListEntryRuns(t.Context(), b.pool, entry, time.Time{}, 10, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(runs) != 1 || runs[0].Status != "succeeded" || runs[0].UploadSkipped != tc.want {
				t.Fatalf("runs = %+v, want one that succeeded with upload_skipped %v", runs, tc.want)
			}
		})
	}
}

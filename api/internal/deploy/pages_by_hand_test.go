package deploy_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

// byHand is a server with a stored connection that builds the site and uploads
// it through a stand-in for Wrangler.
type byHand struct {
	pool        *pgxpool.Pool
	connections *deploy.HostConnectionStore
	connection  deploy.HostConnection
	notifier    *deploy.Notifier
	pages       *deploy.PagesPublisher
	worker      *deploy.Worker
	argsLog     string
}

func connectStoredSite(t *testing.T, connections *deploy.HostConnectionStore) deploy.HostConnection {
	t.Helper()
	connection, err := connections.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "stored-account", Project: "stored-site", ProjectID: "project-id", Address: "https://stored-site.pages.dev",
	}, "stored-token")
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

func newByHand(t *testing.T) *byHand {
	t.Helper()
	pool := testdb.Open(t)
	outputDir, webDir, logDir := t.TempDir(), t.TempDir(), t.TempDir()
	script := writeStaticBuildScript(t, webDir, `mkdir -p "$ASTRO_OUT_DIR"
printf '<h1>ok</h1>' > "$ASTRO_OUT_DIR/index.html"
`)
	argsLog := filepath.Join(logDir, "args")
	wrangler := writeFakeWrangler(t, logDir, `printf '%s\n' "$*" >> `+staticShellQuote(argsLog)+`
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"stored-site","deployment_id":"d1","url":"https://d1.stored-site.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
	connections, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	pages := pagesTestPublisher(outputDir, webDir, wrangler)
	pages.AccountID, pages.Token, pages.Project = "", "", ""
	pages.Connections = connections
	settings := deploy.Settings{Debounce: time.Millisecond}
	return &byHand{
		pool: pool, connections: connections, connection: connectStoredSite(t, connections),
		notifier: deploy.NewNotifier(testdb.Jobs(t, pool), settings), pages: pages, argsLog: argsLog,
		worker: deploy.NewWorker(pool, settings, staticTestPublisher(pool, outputDir, webDir, script), pages),
	}
}

// queue asks for a publish by hand, as Publish now does.
func (b *byHand) queue(t *testing.T) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), b.pool, func(tx pgx.Tx) error {
		return b.notifier.TriggerTx(t.Context(), tx, deploy.Change{Kind: deploy.KindRepublish, Summary: "Republished the site"})
	}); err != nil {
		t.Fatalf("queue a publish by hand: %v", err)
	}
}

func (b *byHand) disconnect(t *testing.T) {
	t.Helper()
	if err := b.connections.Disconnect(t.Context(), b.connection.ID, b.connection.Version, b.connection.Restored); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
}

// workQueued runs the newest queued job.
func (b *byHand) workQueued(t *testing.T) error {
	t.Helper()
	queued := testdb.QueuedArgs[deploy.StaticDeployArgs](t, b.pool, deploy.StaticDeployArgs{}.Kind())
	if len(queued) == 0 {
		t.Fatal("no publish is queued")
	}
	return b.worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: queued[len(queued)-1]})
}

func (b *byHand) uploads(t *testing.T) int {
	t.Helper()
	args, err := os.ReadFile(b.argsLog)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(args), "\n")
}

const connectionChanged = "The publishing connection was changed or removed after this publish was queued, so nothing was uploaded; check the connection, then publish again."

func TestAPublishByHandNeverReachesALaterConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, b *byHand)
	}{
		{"another connection", func(t *testing.T, b *byHand) {
			b.disconnect(t)
			b.connection = connectStoredSite(t, b.connections)
		}},
		{"no connection", func(t *testing.T, b *byHand) { b.disconnect(t) }},
		{"a connection from the environment", func(_ *testing.T, b *byHand) {
			b.pages.AccountID, b.pages.Token, b.pages.Project = "account-1", "token-1", "site-one"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newByHand(t)
			b.queue(t)
			tc.change(t, b)

			if err := b.workQueued(t); err != nil {
				t.Errorf("Work = %v, want no retry of a publish that can never reach its connection", err)
			}
			if n := b.uploads(t); n != 0 {
				t.Errorf("uploads = %d, want none", n)
			}
			if run := lastRun(t, b.pool); run.Status != "failed" || run.FailureReason != connectionChanged {
				t.Errorf("run = %s %q, want failed with %q", run.Status, run.FailureReason, connectionChanged)
			}
			after, err := b.connections.Connection(t.Context())
			if tc.name == "no connection" {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if after != b.connection {
				t.Errorf("connection after the publish = %+v, want it untouched: %+v", after, b.connection)
			}
		})
	}
}

func TestAPublishByHandUploadsWhateverJobRunsIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		args deploy.StaticDeployArgs
	}{
		{"its own job", deploy.StaticDeployArgs{Reason: "manual"}},
		{"a content change that was already waiting", deploy.StaticDeployArgs{Reason: "content_changed"}},
		{"an address purge", deploy.StaticDeployArgs{Reason: "content_changed", AddressPurge: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newByHand(t)
			b.queue(t)

			if err := b.worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: tc.args}); err != nil {
				t.Fatalf("Work: %v", err)
			}
			if n := b.uploads(t); n != 1 {
				t.Fatalf("uploads = %d, want the publish by hand", n)
			}
			connection, err := b.connections.Connection(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !connection.FirstPublishDone || !connection.AutoPublish {
				t.Fatalf("connection after the first publish by hand = %+v, want automatic publishing on", connection)
			}
		})
	}
}

func TestAPublishWithoutAConnectionIDIsNotTheFirstByHand(t *testing.T) {
	b := newByHand(t)

	if err := b.worker.Work(t.Context(), staticJob("manual")); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if n := b.uploads(t); n != 0 {
		t.Errorf("uploads = %d, want none before the first publish by hand for this connection", n)
	}
	after, err := b.connections.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after != b.connection {
		t.Errorf("connection = %+v, want it untouched: %+v", after, b.connection)
	}
}

func TestAPublishByHandTriedAgainKeepsItsConnection(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first func(t *testing.T, b *byHand)
	}{
		{"after a failure", func(t *testing.T, b *byHand) {
			host := b.pages.Host
			b.pages.Host = &pagesHostStub{err: errors.New("cloudflare is down")}
			if err := b.workQueued(t); err == nil {
				t.Fatal("Work with an unreachable host = nil, want the failure returned for another attempt")
			}
			b.pages.Host = host
		}},
		{"after the worker stopped", func(t *testing.T, b *byHand) {
			stopped := deploy.NewWorker(b.pool, deploy.Settings{}, deploy.PublisherFunc(func(context.Context, deploy.PublishEvent) error {
				panic("the worker stopped")
			}))
			defer func() { _ = recover() }()
			_ = stopped.Work(t.Context(), staticJob("manual"))
			t.Fatal("the first worker did not stop")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newByHand(t)
			b.queue(t)
			tc.first(t, b)

			if err := b.workQueued(t); err != nil {
				t.Fatalf("second attempt: %v", err)
			}
			if n := b.uploads(t); n != 1 {
				t.Fatalf("uploads = %d, want the publish by hand", n)
			}
		})
	}
}

func TestARetryBelongsToTheConnectionOfItsTime(t *testing.T) {
	b := newByHand(t)
	b.queue(t)
	if err := b.workQueued(t); err != nil {
		t.Fatalf("first publish: %v", err)
	}
	retry := func() {
		t.Helper()
		run := lastRun(t, b.pool)
		if _, err := b.pool.Exec(t.Context(), `DELETE FROM river_job`); err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(t.Context(), b.pool, func(tx pgx.Tx) error {
			return b.notifier.RetryTx(t.Context(), tx, run.ID, deploy.Change{Kind: run.Kind, Summary: "Retried run"})
		}); err != nil {
			t.Fatalf("queue a retry: %v", err)
		}
	}
	replace := func() {
		t.Helper()
		var err error
		if b.connection, err = b.connections.Connection(t.Context()); err != nil {
			t.Fatal(err)
		}
		b.disconnect(t)
		b.connection = connectStoredSite(t, b.connections)
	}

	retry()
	replace()
	if err := b.workQueued(t); err != nil {
		t.Errorf("Work of the retry = %v, want no further attempt", err)
	}
	if n := b.uploads(t); n != 1 {
		t.Errorf("uploads after a retry queued for the earlier connection = %d, want only the first publish", n)
	}
	if run := lastRun(t, b.pool); run.Status != "failed" || run.FailureReason != connectionChanged {
		t.Errorf("retry run = %s %q, want failed with %q", run.Status, run.FailureReason, connectionChanged)
	}

	retry()
	if err := b.workQueued(t); err != nil {
		t.Fatalf("retry for the current connection: %v", err)
	}
	if n := b.uploads(t); n != 2 {
		t.Errorf("uploads after a retry queued for the current connection = %d, want one more", n)
	}
}

func TestAPublishByHandForTheEnvironmentIgnoresTheStoredConnection(t *testing.T) {
	b := newByHand(t)
	b.pages.AccountID, b.pages.Token, b.pages.Project = "account-1", "token-1", "site-one"
	b.notifier = deploy.NewNotifier(testdb.Jobs(t, b.pool), deploy.Settings{HostFromEnvironment: true})
	b.queue(t)

	if err := b.workQueued(t); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if n := b.uploads(t); n != 1 {
		t.Fatalf("uploads = %d, want the environment connection's", n)
	}
}

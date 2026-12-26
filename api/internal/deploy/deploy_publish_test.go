package deploy

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/botauth"
	"gocms/api/internal/db"
	"gocms/api/internal/logging"
)

var (
	migrateOnce sync.Once
	migrateErr  error
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	migrateOnce.Do(func() { migrateErr = db.Migrate(ctx, pool) })
	if migrateErr != nil {
		pool.Close()
		t.Fatalf("migrate test database: %v", migrateErr)
	}
	t.Cleanup(pool.Close)
	return pool
}

func seedTags(t *testing.T, pool *pgxpool.Pool, tags ...string) {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := RecordTagsTx(context.Background(), tx, tags); err != nil {
		t.Fatalf("record tags: %v", err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRecordTagsTxBumpsDurablePurgeGenerations(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := uuid.NewString()[:8]
	firstTag := "entry:generation-" + suffix
	secondTag := "list:generation-" + suffix
	seedTags(t, pool, firstTag, secondTag)

	generations, err := ReadPurgeGenerations(ctx, pool)
	if err != nil {
		t.Fatalf("read generations: %v", err)
	}
	byTag := make(map[string]uint64, len(generations))
	for _, generation := range generations {
		byTag[generation.Tag] = generation.Generation
	}
	first := byTag[firstTag]
	if first == 0 || byTag[secondTag] != first {
		t.Fatalf("generations for one write = %d and %d, want the same non-zero generation", first, byTag[secondTag])
	}
	latest, err := LatestPurgeGeneration(ctx, pool)
	if err != nil {
		t.Fatalf("read latest generation: %v", err)
	}
	if latest < first {
		t.Fatalf("latest generation = %d, want at least the write's %d", latest, first)
	}

	seedTags(t, pool, firstTag)
	latest, err = LatestPurgeGeneration(ctx, pool)
	if err != nil {
		t.Fatalf("read latest generation after rewrite: %v", err)
	}
	if latest <= first {
		t.Fatalf("generation after rewrite = %d, want greater than %d", latest, first)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rolledBack := "entry:rolled-back-" + suffix
	if err := RecordTagsTx(ctx, tx, []string{rolledBack}); err != nil {
		t.Fatalf("record rolled-back tag: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM purge_generations WHERE tag = $1)`, rolledBack).Scan(&exists); err != nil {
		t.Fatalf("read rolled-back generation: %v", err)
	}
	if exists {
		t.Fatal("rolled-back write left a durable purge generation")
	}
}

func TestPurgeGenerationOrderFollowsCommitOrder(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := uuid.NewString()[:8]
	firstTag := "entry:commit-first-" + suffix
	secondTag := "entry:commit-second-" + suffix

	first, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(context.Background()) }()
	if err := RecordTagsTx(ctx, first, []string{firstTag}); err != nil {
		t.Fatalf("record first tag: %v", err)
	}
	second, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Rollback(context.Background()) }()
	done := make(chan error, 1)
	go func() {
		if err := RecordTagsTx(ctx, second, []string{secondTag}); err != nil {
			done <- err
			return
		}
		done <- second.Commit(ctx)
	}()
	select {
	case err := <-done:
		_ = first.Rollback(context.Background())
		t.Fatalf("second write finished before the first commit (err %v); generation order would not be commit order", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := first.Commit(ctx); err != nil {
		t.Fatalf("commit first write: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("commit second write: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second write did not finish after the first commit")
	}

	generations, err := ReadPurgeGenerations(ctx, pool)
	if err != nil {
		t.Fatalf("read generations: %v", err)
	}
	byTag := make(map[string]uint64, len(generations))
	for _, generation := range generations {
		byTag[generation.Tag] = generation.Generation
	}
	if byTag[firstTag] >= byTag[secondTag] {
		t.Fatalf("commit generations = %d then %d, want increasing", byTag[firstTag], byTag[secondTag])
	}
}

func TestWorkerDrainsPendingTagsExactlyOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	suffix := uuid.NewString()[:8]
	want := []string{"entry:" + suffix, "list:post:en", "site"}
	seedTags(t, pool, want[0], want[1], want[2], want[0])

	var events []PublishEvent
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(ctx context.Context, event PublishEvent) error {
		events = append(events, event)
		return nil
	}))
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("first work: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("publisher events = %d, want 1", len(events))
	}
	if !reflect.DeepEqual(events[0].Tags, want) {
		t.Fatalf("published tags = %#v, want %#v", events[0].Tags, want)
	}
	var pending int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pending_publish_tags`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending tags after drain = %d, want 0", pending)
	}

	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "retry"}}); err != nil {
		t.Fatalf("second work: %v", err)
	}
	if len(events) != 2 || len(events[1].Tags) != 0 {
		t.Fatalf("second drain events = %#v; tags were not drained exactly once", events)
	}
}

func TestWorkerRestoresDrainedTagsForRetry(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	tag := "entry:retry-" + uuid.NewString()[:8]
	seedTags(t, pool, tag)

	attempts := 0
	var events [][]string
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(ctx context.Context, event PublishEvent) error {
		attempts++
		events = append(events, append([]string{}, event.Tags...))
		if attempts == 1 {
			return errors.New("temporary publisher failure")
		}
		return nil
	}))
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err == nil {
		t.Fatal("first work succeeded, want publisher error")
	}
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("retry work: %v", err)
	}
	if len(events) != 2 || !reflect.DeepEqual(events[0], []string{tag}) || !reflect.DeepEqual(events[1], []string{tag}) {
		t.Fatalf("retry events = %#v, want the drained tag on both attempts", events)
	}
}

func TestWorkerSnoozesWhenTagsArriveDuringRun(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	first := "entry:first-" + uuid.NewString()[:8]
	second := "entry:second-" + uuid.NewString()[:8]
	seedTags(t, pool, first)

	var runs [][]string
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(ctx context.Context, event PublishEvent) error {
		runs = append(runs, append([]string{}, event.Tags...))
		if len(runs) == 1 {
			_, err := pool.Exec(ctx, `INSERT INTO pending_publish_tags (tag) VALUES ($1)`, second)
			return err
		}
		return nil
	}))
	err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}})
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) {
		t.Fatalf("first work error = %v, want JobSnooze", err)
	}
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err != nil {
		t.Fatalf("second work: %v", err)
	}
	if len(runs) != 2 || !reflect.DeepEqual(runs[0], []string{first}) || !reflect.DeepEqual(runs[1], []string{second}) {
		t.Fatalf("runs = %#v, want first then second tag", runs)
	}
}

func workTestHook(t *testing.T, pool *pgxpool.Pool, hookURL, secret string, signer *botauth.Signer, args HookArgs) error {
	t.Helper()
	var runID int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status, kind, hook_name) VALUES ('running', 'hook', 'backup') RETURNING id`).Scan(&runID); err != nil {
		t.Fatalf("insert hook run: %v", err)
	}
	args.RunID = runID
	args.Name = "backup"
	worker := NewHookWorker(pool, []HookConfig{{Name: "backup", URL: logging.Secret(hookURL)}}, logging.Secret(secret), signer)
	return worker.Work(context.Background(), &river.Job[HookArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 3},
		Args:   args,
	})
}

func TestHookWorkerSendsSignedTags(t *testing.T) {
	type call struct {
		body      map[string]any
		signature string
	}
	calls := make(chan call, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Errorf("decode hook body: %v", err)
		}
		mac := hmac.New(sha256.New, []byte("secret"))
		mac.Write(body)
		calls <- call{body: decoded, signature: r.Header.Get("X-CMS-Signature")}
		if r.Header.Get("X-CMS-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Errorf("bad hook signature %q", r.Header.Get("X-CMS-Signature"))
		}
		if r.Header.Get("Signature") != "" || r.Header.Get("Signature-Input") != "" || r.Header.Get("Signature-Agent") != "" {
			t.Errorf("hook carries Web Bot Auth headers without a signing key")
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	args := HookArgs{Reason: "content_changed", Tags: []string{"entry:1", "site"}, ChangedAt: time.Now()}
	if err := workTestHook(t, testPool(t), server.URL, "secret", nil, args); err != nil {
		t.Fatalf("work hook: %v", err)
	}
	select {
	case got := <-calls:
		tags, ok := got.body["tags"].([]any)
		if !ok || len(tags) != 2 || tags[0] != "entry:1" || tags[1] != "site" {
			t.Fatalf("hook tags = %#v, want entry:1 and site", got.body["tags"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("hook was not called")
	}
}

func TestHookWorkerSignsWebBotAuth(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(0x70 + i)
	}
	key, err := botauth.ParseKey(base64.StdEncoding.EncodeToString(seed))
	if err != nil {
		t.Fatalf("ParseKey: %v", err)
	}
	signer, err := botauth.NewSigner(key, "https://site.example")
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	var host, agent, input, signatureHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host = r.Host
		agent = r.Header.Get("Signature-Agent")
		input = r.Header.Get("Signature-Input")
		signatureHeader = r.Header.Get("Signature")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	if err := workTestHook(t, testPool(t), server.URL, "", signer, HookArgs{Reason: "manual", ChangedAt: time.Now()}); err != nil {
		t.Fatalf("work hook: %v", err)
	}

	wantAgent := `sig1="https://site.example/.well-known/http-message-signatures-directory"`
	if agent != wantAgent {
		t.Fatalf("Signature-Agent = %q, want %q", agent, wantAgent)
	}
	params := strings.TrimPrefix(input, "sig1=")
	if params == input {
		t.Fatalf("Signature-Input = %q, want sig1 dictionary member", input)
	}
	covered := `("@authority" "signature-agent";key="sig1")`
	if !strings.HasPrefix(params, covered+";") {
		t.Fatalf("Signature-Input covered components = %q, want prefix %q", params, covered)
	}
	parts := strings.Split(strings.TrimPrefix(params, covered+";"), ";")
	if len(parts) != 5 {
		t.Fatalf("Signature-Input parameters = %#v", parts)
	}
	created, err := strconv.ParseInt(strings.TrimPrefix(parts[0], "created="), 10, 64)
	if err != nil {
		t.Fatalf("created parameter: %v", err)
	}
	expires, err := strconv.ParseInt(strings.TrimPrefix(parts[1], "expires="), 10, 64)
	if err != nil {
		t.Fatalf("expires parameter: %v", err)
	}
	if expires-created != 300 {
		t.Fatalf("expires-created = %d, want 300", expires-created)
	}
	if parts[2] != `keyid="`+key.KeyID()+`"` || parts[3] != `alg="ed25519"` || parts[4] != `tag="web-bot-auth"` {
		t.Fatalf("signature metadata = %#v", parts[2:])
	}

	encoded := strings.TrimPrefix(signatureHeader, "sig1=:")
	if encoded == signatureHeader || !strings.HasSuffix(encoded, ":") {
		t.Fatalf("Signature = %q, want sig1 byte sequence", signatureHeader)
	}
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(encoded, ":"))
	if err != nil {
		t.Fatalf("decode Signature: %v", err)
	}
	base := "\"@authority\": " + host + "\n" +
		"\"signature-agent\";key=\"sig1\": \"https://site.example/.well-known/http-message-signatures-directory\"\n" +
		"\"@signature-params\": " + params
	if !ed25519.Verify(key.Public(), []byte(base), signature) {
		t.Fatal("webhook Web Bot Auth signature does not verify")
	}
	changed := strings.Replace(base, `"https://site.example/.well-known/http-message-signatures-directory"`, `"https://attacker.example/.well-known/http-message-signatures-directory"`, 1)
	if ed25519.Verify(key.Public(), []byte(changed), signature) {
		t.Fatal("webhook signature still verifies after changing Signature-Agent")
	}
}

func TestDrainPendingTagsConcurrentlyReturnsEachTagOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	suffix := uuid.NewString()[:8]
	seedTags(t, pool, "entry:a-"+suffix, "entry:b-"+suffix, "entry:c-"+suffix)

	type result struct {
		tags []string
		err  error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			tags, _, _, err := drainPendingTags(ctx, pool)
			results <- result{tags: tags, err: err}
		}()
	}
	seen := map[string]int{}
	for i := 0; i < 2; i++ {
		got := <-results
		if got.err != nil {
			t.Fatalf("concurrent drain: %v", got.err)
		}
		for _, tag := range got.tags {
			seen[tag]++
		}
	}
	if len(seen) != 3 {
		t.Fatalf("drained tag set = %#v, want 3 distinct tags", seen)
	}
	for tag, count := range seen {
		if count != 1 {
			t.Fatalf("tag %s returned %d times", tag, count)
		}
	}
}

func TestWorkerRestoresDrainedTagsWhenJobContextEnds(t *testing.T) {
	pool := testPool(t)
	if _, err := pool.Exec(context.Background(), `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	tag := "entry:timeout-" + uuid.NewString()[:8]
	seedTags(t, pool, tag)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error {
		cancel()
		return context.DeadlineExceeded
	}))
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err == nil {
		t.Fatal("work succeeded, want publisher error")
	}
	var pending int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pending_publish_tags WHERE tag = $1`, tag).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("drained tag after a cancelled job = %d rows, want it restored", pending)
	}
}

// A failed deploy puts its tags back with their first pending time, and a
// second write to a pending tag does not move it: the health check dates the
// oldest unpublished change from it.
func TestPendingSinceSurvivesRewritesAndFailedDeploys(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatalf("clear pending tags: %v", err)
	}
	tag := "entry:since-" + uuid.NewString()[:8]
	if _, err := pool.Exec(ctx, `INSERT INTO pending_publish_tags (tag, changed_at, pending_since)
		VALUES ($1, now() - interval '40 minutes', now() - interval '40 minutes')`, tag); err != nil {
		t.Fatal(err)
	}
	seedTags(t, pool, tag)
	worker := NewWorker(pool, Settings{Debounce: time.Millisecond}, PublisherFunc(func(context.Context, PublishEvent) error {
		return errors.New("deploy hook returned 502")
	}))
	if err := worker.Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "content_changed"}}); err == nil {
		t.Fatal("work succeeded, want publisher error")
	}
	var age time.Duration
	var changedRecently bool
	if err := pool.QueryRow(ctx, `SELECT extract(epoch FROM now() - pending_since)::bigint * 1000000000,
		changed_at > now() - interval '1 minute' FROM pending_publish_tags WHERE tag = $1`, tag).Scan(&age, &changedRecently); err != nil {
		t.Fatal(err)
	}
	if age < 39*time.Minute {
		t.Fatalf("pending_since is %v old after a rewrite and a failed deploy, want the first write 40 minutes ago", age)
	}
	if !changedRecently {
		t.Fatal("changed_at did not move forward with the newer write")
	}
}

// Saves that wait for the pending work can hold every other connection.
func TestStartRunNeedsNoSecondConnection(t *testing.T) {
	cfg := testPool(t).Config()
	cfg.MinConns, cfg.MaxConns = 0, 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	static := &StaticPublisher{Active: func(ctx context.Context, q RowQuerier) (bool, error) {
		var on bool
		err := q.QueryRow(ctx, `SELECT false`).Scan(&on)
		return on, err
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := NewWorker(pool, Settings{}, static).startRun(ctx, staticJob(time.Now().UnixNano(), "manual"), false); err != nil {
		t.Errorf("start a run on a pool of one connection: %v", err)
	}
}

func TestWorkerRecordsStaticBuilds(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	mode := func(static bool) *StaticPublisher {
		return &StaticPublisher{Pool: pool, OutputDir: t.TempDir(), Active: func(context.Context, RowQuerier) (bool, error) { return static, nil }}
	}
	if _, builds := NewWorker(pool, Settings{}, mode(true)).readStaticMode(ctx, pool); !builds {
		t.Fatal("readStaticMode = no build for a static publisher in static mode")
	}
	if _, builds := NewWorker(pool, Settings{}, PublisherFunc(func(context.Context, PublishEvent) error { return nil })).readStaticMode(ctx, pool); builds {
		t.Fatal("readStaticMode = build with no static publisher")
	}
	// Server mode: the static publisher builds nothing and the deploy succeeds.
	var before int64
	if err := pool.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM deploys`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := NewWorker(pool, Settings{}, mode(false)).Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "manual"}}); err != nil {
		t.Fatalf("server-mode deploy: %v", err)
	}
	var builds int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deploys WHERE id > $1 AND static_build`, before).Scan(&builds); err != nil {
		t.Fatal(err)
	}
	if builds != 0 {
		t.Fatal("a server-mode deploy was recorded as a static build")
	}

	// The mode flips to static after the worker read it. The run leaves the
	// change of the switch to one that builds, instead of collecting it without
	// a build.
	if _, err := pool.Exec(ctx, `INSERT INTO pending_publish_tags (tag, changed_at) VALUES ('mode-flip', now()) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM deploys`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	flips := &StaticPublisher{Active: func(context.Context, RowQuerier) (bool, error) { return reads.Add(1) > 1, nil }}
	err := NewWorker(pool, Settings{}, flips).Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "manual"}})
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) {
		t.Errorf("deploy with a mode flip = %v, want it to run again", err)
	}
	var waiting, deploys int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM pending_publish_tags WHERE tag = 'mode-flip'),
		(SELECT count(*) FROM deploys WHERE id > $1)`, before).Scan(&waiting, &deploys); err != nil {
		t.Fatal(err)
	}
	if waiting != 1 || deploys != 0 {
		t.Errorf("%d changes waiting and %d deploys recorded, want 1 and 0", waiting, deploys)
	}
	// The same switch, and the read that would see it fails.
	reads.Store(0)
	unreadable := errors.New("the database is out of connections")
	flips.Active = func(context.Context, RowQuerier) (bool, error) {
		if reads.Add(1) > 1 {
			return false, unreadable
		}
		return false, nil
	}
	if err := NewWorker(pool, Settings{}, flips).Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "manual"}}); !errors.Is(err, unreadable) {
		t.Errorf("deploy with an unreadable mode = %v, want %v", err, unreadable)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pending_publish_tags WHERE tag = 'mode-flip'`).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	if waiting != 1 {
		t.Errorf("%d changes waiting after a failed read, want 1", waiting)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM pending_publish_tags WHERE tag = 'mode-flip'`); err != nil {
		t.Fatal(err)
	}
}

func TestHookWorkerSignsTimestamp(t *testing.T) {
	type call struct {
		body                 []byte
		timestamp, signature string
	}
	calls := make(chan call, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls <- call{body: body, timestamp: r.Header.Get("X-CMS-Timestamp"), signature: r.Header.Get("X-CMS-Timestamp-Signature")}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	if err := workTestHook(t, testPool(t), server.URL, "secret", nil, HookArgs{Reason: "manual", ChangedAt: time.Now()}); err != nil {
		t.Fatalf("work hook: %v", err)
	}
	got := <-calls
	sent, err := strconv.ParseInt(got.timestamp, 10, 64)
	if err != nil {
		t.Fatalf("X-CMS-Timestamp = %q: %v", got.timestamp, err)
	}
	if age := time.Since(time.Unix(sent, 0)); age < -time.Minute || age > time.Minute {
		t.Fatalf("X-CMS-Timestamp is %s away from now", age)
	}
	mac := hmac.New(sha256.New, []byte("secret"))
	mac.Write([]byte(got.timestamp + "."))
	mac.Write(got.body)
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); got.signature != want {
		t.Fatalf("X-CMS-Timestamp-Signature = %q, want %q", got.signature, want)
	}
}

// A static build reads the API of the server it runs on. An older server would
// export a field that is admin-only in the model published since.
func TestStaticBuildWaitsForAServerWithThePublishedModel(t *testing.T) {
	pool := testPool(t)
	ctx := t.Context()
	forget := func() {
		if _, err := pool.Exec(context.WithoutCancel(ctx), `DELETE FROM published_content_model`); err != nil {
			t.Fatal(err)
		}
	}
	forget()
	t.Cleanup(forget)
	builds := 0
	building := errors.New("the static build ran")
	work := func(hash string, static bool) error {
		mode := &StaticPublisher{Active: func(context.Context, RowQuerier) (bool, error) { return static, nil }}
		runs := PublisherFunc(func(context.Context, PublishEvent) error { builds++; return building })
		return NewWorker(pool, Settings{}, runs, mode).WithModel(hash).Work(ctx, &river.Job[StaticDeployArgs]{Args: StaticDeployArgs{Reason: "manual"}})
	}
	for _, tc := range []struct {
		name, record, hash string
		static, builds     bool
	}{
		{"no record", "", "old", true, true},
		{"the published model", "new", "new", true, true},
		{"an older server", "new", "old", true, false},
		{"an older server without static builds", "new", "old", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forget()
			if tc.record != "" {
				if _, err := pool.Exec(ctx, `INSERT INTO published_content_model (hash, pending) VALUES ($1, false)`, tc.record); err != nil {
					t.Fatal(err)
				}
			}
			builds = 0
			err := work(tc.hash, tc.static)
			var snooze *river.JobSnoozeError
			if left := errors.As(err, &snooze); left == tc.builds || (builds == 1) != tc.builds {
				t.Errorf("published %d times, error %v; want published = %v", builds, err, tc.builds)
			}
		})
	}

	t.Run("a newer server publishes its model while an older one waits to build", func(t *testing.T) {
		forget()
		builds = 0
		var before, after int64
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM deploys`).Scan(&before); err != nil {
			t.Fatal(err)
		}
		newer, err := db.LockSession(ctx, pool, staticBuildLockKey)
		if err != nil {
			t.Fatal(err)
		}
		release := sync.OnceFunc(func() { db.CloseSession(newer) })
		defer release()
		older := make(chan error, 1)
		go func() { older <- work("old", true) }()
		deadline := time.Now().Add(10 * time.Second)
		for waiting := false; !waiting; time.Sleep(10 * time.Millisecond) {
			// A session lock on a bigint key shows its halves as classid and objid.
			if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
				AND classid::bigint = ($1::bigint >> 32) & 4294967295 AND objid::bigint = $1::bigint & 4294967295
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`, staticBuildLockKey).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if !waiting && time.Now().After(deadline) {
				t.Fatal("the older server never waited for the build lock")
			}
		}
		if _, err := pool.Exec(ctx, `INSERT INTO published_content_model (hash, pending) VALUES ('new', false)`); err != nil {
			t.Fatal(err)
		}
		release()
		err = <-older
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM deploys`).Scan(&after); err != nil {
			t.Fatal(err)
		}
		var snooze *river.JobSnoozeError
		if !errors.As(err, &snooze) || builds != 0 || after != before {
			t.Errorf("the older server published %d times and started %d runs, error %v; want it to leave the build", builds, after-before, err)
		}
	})
}

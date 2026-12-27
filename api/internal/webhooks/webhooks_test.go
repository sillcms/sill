package webhooks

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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/botauth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/testdb"
)

const testSecret = "0123456789abcdef-secret"

type noopPublic struct{}

func (noopPublic) PublicContentChangedTx(context.Context, pgx.Tx, []string, ...deploy.Change) error {
	return nil
}

func insertOnlyClient(t *testing.T, pool *pgxpool.Pool) *river.Client[pgx.Tx] {
	t.Helper()
	jobs, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	return jobs
}

func testSecrets(t *testing.T) *Secrets {
	t.Helper()
	secrets, err := NewSecrets("test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	return secrets
}

func testStore(t *testing.T, pool *pgxpool.Pool, allowPrivate bool) *Store {
	t.Helper()
	return NewStore(pool, insertOnlyClient(t, pool), testSecrets(t), allowPrivate)
}

func createEndpoint(t *testing.T, store *Store, url string, events ...string) Endpoint {
	t.Helper()
	e, err := store.Create(t.Context(), Input{Changes: Changes{URL: url, Events: events}, Secret: testSecret})
	if err != nil {
		t.Fatalf("create endpoint: %v", err)
	}
	return e.Endpoint
}

type queued struct {
	Args    DeliverArgs
	Payload map[string]any
}

func deliveries(t *testing.T, pool *pgxpool.Pool) []queued {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT args FROM river_job WHERE kind = 'webhook_delivery' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	raws, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		t.Fatal(err)
	}
	out := []queued{}
	for _, raw := range raws {
		var q queued
		if err := json.Unmarshal(raw, &q.Args); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(q.Args.Payload, &q.Payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, q)
	}
	return out
}

var nonPublicHosts = []string{
	"127.0.0.1", "127.8.9.10:8443", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1",
	"169.254.169.254", "100.64.0.1", "0.0.0.0", "0.1.2.3",
	"[::1]", "[::]", "[fc00::1]", "[fd12:3456::1]", "[fe80::1]", "[fe80::1%25eth0]",
	"[::ffff:127.0.0.1]", "[::ffff:10.0.0.1]", "[::ffff:169.254.169.254]",
	"localhost", "LOCALHOST.", "api.localhost",
	"2130706433", "167772161", "0x7f000001", "0x7f.1", "0X7F.0.0.1", "127.1", "10.1", "0177.0.0.1", "0177.1",
	"08.8.8.8", "127.0.0.1.",
}

func TestCreateRefusesNonPublicHosts(t *testing.T) {
	store := testStore(t, testdb.Open(t), false)
	for _, host := range nonPublicHosts {
		_, err := store.Create(t.Context(), Input{Changes: Changes{URL: "https://" + host + "/in", Events: []string{content.EventPublished}}, Secret: testSecret})
		verr, ok := errors.AsType[ValidationError](err)
		if !ok || verr.Field != "url" {
			t.Errorf("Create with host %s error = %v, want a url ValidationError", host, err)
		}
	}
	for _, host := range []string{"8.8.8.8", "8.8.8.8.", "[2606:4700::1111]", "hooks.example.test", "1password.com", "123.example.test", "0x1.example.test", "1-2-3-4.example.test"} {
		if _, err := store.Create(t.Context(), Input{Changes: Changes{URL: "https://" + host + "/in", Events: []string{content.EventPublished}}, Secret: testSecret}); err != nil {
			t.Errorf("Create with public host %s = %v, want nil", host, err)
		}
	}

	dev := testStore(t, testdb.Open(t), true)
	if _, err := dev.Create(t.Context(), Input{Changes: Changes{URL: "https://127.0.0.1:8443/in", Events: []string{content.EventPublished}}, Secret: testSecret}); err != nil {
		t.Errorf("Create on loopback with private addresses allowed = %v, want nil", err)
	}
}

func TestCreateValidates(t *testing.T) {
	store := testStore(t, testdb.Open(t), false)
	bad := []Input{
		{Changes: Changes{URL: "http://hooks.example.test/in", Events: []string{content.EventPublished}}, Secret: testSecret},
		{Changes: Changes{URL: "https://user:pw@hooks.example.test/in", Events: []string{content.EventPublished}}, Secret: testSecret},
		{Changes: Changes{URL: "/relative", Events: []string{content.EventPublished}}, Secret: testSecret},
		{Changes: Changes{URL: "https://hooks.example.test/in", Events: nil}, Secret: testSecret},
		{Changes: Changes{URL: "https://hooks.example.test/in", Events: []string{"entry.created"}}, Secret: testSecret},
		{Changes: Changes{URL: "https://hooks.example.test/in", Events: []string{content.EventPublished}}, Secret: "short"},
	}
	for _, in := range bad {
		var verr ValidationError
		if _, err := store.Create(t.Context(), in); !errors.As(err, &verr) {
			t.Errorf("Create(%+v) error = %v, want ValidationError", in, err)
		}
	}

	e := createEndpoint(t, store, "https://hooks.example.test/in",
		content.EventUpdated, content.EventPublished, content.EventUpdated)
	if want := []string{content.EventPublished, content.EventUpdated}; strings.Join(e.Events, ",") != strings.Join(want, ",") {
		t.Errorf("events = %v, want %v", e.Events, want)
	}
	list, err := store.List(t.Context(), 0, 0)
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %v, %v", list, err)
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), testSecret) {
		t.Errorf("listed endpoint leaks the secret: %s", raw)
	}
	if _, err := store.Delete(t.Context(), e.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Delete(t.Context(), e.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Delete = %v, want ErrNotFound", err)
	}
}

func TestContentWritesQueueDeliveriesInTheirTransaction(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := testStore(t, pool, false)
	lifecycle := createEndpoint(t, store, "https://a.example.test/hook", content.EventPublished, content.EventDeleted)
	updates := createEndpoint(t, store, "https://b.example.test/hook", content.EventUpdated)
	notifier := NewNotifier(insertOnlyClient(t, pool), "https://site.example.test/")
	entries := content.NewStore(pool, noopPublic{}).WithEntryEvents(notifier)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	in := content.Input{Type: "post", Slug: "hello", Lang: "en", Title: "Hello",
		Body: json.RawMessage(`[{"_type":"block","children":[{"_type":"span","text":"secret draft text"}]}]`)}
	entry, err := entries.Create(ctx, in, editor)
	if err != nil {
		t.Fatal(err)
	}
	if got := deliveries(t, pool); len(got) != 0 {
		t.Fatalf("draft create queued %d deliveries, want 0", len(got))
	}

	if _, err := entries.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatal(err)
	}
	got := deliveries(t, pool)
	if len(got) != 1 || got[0].Args.EndpointID != lifecycle.ID {
		t.Fatalf("publish queued %+v, want one delivery to the lifecycle endpoint", got)
	}
	p := got[0].Payload
	if p["event"] != content.EventPublished || p["entry_id"] != entry.ID.String() || p["type"] != "post" ||
		p["lang"] != "en" || p["slug"] != "hello" || p["url"] != "https://site.example.test/blog/hello/" {
		t.Errorf("payload = %v", p)
	}
	if _, err := time.Parse(time.RFC3339Nano, p["timestamp"].(string)); err != nil {
		t.Errorf("timestamp = %v: %v", p["timestamp"], err)
	}
	if strings.Contains(string(got[0].Args.Payload), "secret draft text") {
		t.Errorf("payload carries the entry body: %s", got[0].Args.Payload)
	}

	in.Title = "Hello again"
	drafted, err := entries.Update(ctx, entry.ID, in, editor)
	if err != nil {
		t.Fatal(err)
	}
	if got := deliveries(t, pool); len(got) != 1 {
		t.Fatalf("saving a working draft queued %d deliveries, want none beyond the publish", len(got)-1)
	}
	if _, err := entries.PublishDraft(ctx, entry.ID, drafted.Version, editor); err != nil {
		t.Fatal(err)
	}
	got = deliveries(t, pool)
	if len(got) != 2 || got[1].Args.EndpointID != updates.ID || got[1].Args.Event != content.EventUpdated {
		t.Fatalf("update queued %+v, want an entry.updated delivery to the updates endpoint", got)
	}

	// Deliveries are rows in the caller's transaction, so a rollback drops them.
	other, err := entries.Create(ctx, content.Input{Type: "post", Slug: "other", Lang: "en", Title: "Other"}, editor)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := notifier.EntryEventTx(ctx, tx, content.EventPublished, other); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got := deliveries(t, pool); len(got) != 2 {
		t.Fatalf("rolled-back event left %d deliveries, want 2", len(got))
	}

	if _, err := entries.Delete(ctx, entry.ID, nil); err != nil {
		t.Fatal(err)
	}
	got = deliveries(t, pool)
	if len(got) != 3 || got[2].Args.EndpointID != lifecycle.ID || got[2].Payload["event"] != content.EventDeleted {
		t.Fatalf("delete queued %+v, want an entry.deleted delivery to the lifecycle endpoint", got)
	}
}

type receiver struct {
	srv      *httptest.Server
	hits     atomic.Int32
	mu       sync.Mutex
	header   http.Header
	body     []byte
	statuses []int
}

// newReceiver answers each request with the next status, repeating the last.
func newReceiver(t *testing.T, statuses ...int) *receiver {
	r := &receiver{statuses: statuses}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := int(r.hits.Add(1))
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.header, r.body = req.Header.Clone(), body
		r.mu.Unlock()
		w.WriteHeader(r.statuses[min(n, len(r.statuses))-1])
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func testJob(id int64, endpoint uuid.UUID) *river.Job[DeliverArgs] {
	return &river.Job[DeliverArgs]{
		JobRow: &rivertype.JobRow{ID: id},
		Args: DeliverArgs{EndpointID: endpoint, Event: content.EventPublished,
			Payload: json.RawMessage(`{"event":"entry.published","slug":"hello"}`)},
	}
}

type endpointOutcome struct {
	status *int
	err    string
	at     *time.Time
}

func lastOutcome(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) endpointOutcome {
	t.Helper()
	var o endpointOutcome
	if err := pool.QueryRow(t.Context(), `SELECT last_status, last_error, last_delivery_at FROM webhook_endpoints WHERE id = $1`, id).
		Scan(&o.status, &o.err, &o.at); err != nil {
		t.Fatal(err)
	}
	return o
}

func hmacHex(secret string, parts ...string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	for _, p := range parts {
		mac.Write([]byte(p))
	}
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestDeliveryHasNoURLForATypeWithoutPages(t *testing.T) {
	pool := testdb.Open(t)
	createEndpoint(t, testStore(t, pool, false), "https://a.example.test/hook", content.EventPublished)
	declare := func(key, pattern string) model.Type {
		return model.Type{Key: key, Label: key + "s", Singular: key, Plural: key + "s", Icon: "mic", URLPattern: pattern, ListColumns: []string{"title"}}
	}
	m, err := model.New(declare("speaker", ""), declare("event", "/events/{slug}"))
	if err != nil {
		t.Fatal(err)
	}
	notifier := NewNotifier(insertOnlyClient(t, pool), "https://site.example.test/").WithModel(m)
	entries := content.NewStore(pool, noopPublic{}).WithEntryEvents(notifier).WithModel(m)
	author := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	for typ, slug := range map[string]string{"speaker": "ada", "event": "keynote"} {
		entry, err := entries.Create(t.Context(), content.Input{Type: typ, Slug: slug, Lang: "en", Title: slug}, author)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entries.SetStatus(t.Context(), entry.ID, "published"); err != nil {
			t.Fatal(err)
		}
	}
	got := deliveries(t, pool)
	if len(got) != 2 {
		t.Fatalf("queued %d deliveries, want 2", len(got))
	}
	urls := map[string]any{}
	for _, delivery := range got {
		urls[delivery.Payload["type"].(string)] = delivery.Payload["url"]
	}
	if url := urls["speaker"]; url != "" {
		t.Errorf("url of an entry without a page = %q, want none", url)
	}
	if url := urls["event"]; url != "https://site.example.test/events/keynote/" {
		t.Errorf("url of a declared type with pages = %q, want its page", url)
	}
}

func TestDeliveryOfAHomepageHasTheLanguageRootAsURL(t *testing.T) {
	pool := testdb.Open(t)
	createEndpoint(t, testStore(t, pool, false), "https://a.example.test/hook", Events...)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	notifier := NewNotifier(insertOnlyClient(t, pool), "https://site.example.test/")
	entries := content.NewStore(pool, noopPublic{}).WithEntryEvents(notifier)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	for _, home := range []content.Input{
		{Type: "page", Slug: "about", Lang: "en", Title: "About"},
		{Type: "post", Slug: "hallo", Lang: "de", Title: "Hallo"},
	} {
		t.Run(home.Type, func(t *testing.T) {
			if _, err := pool.Exec(t.Context(), `DELETE FROM river_job`); err != nil {
				t.Fatal(err)
			}
			entry, err := entries.Create(t.Context(), home, editor)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ($1, $2)
				ON CONFLICT (lang) DO UPDATE SET home_entry_id = EXCLUDED.home_entry_id`, home.Lang, entry.ID); err != nil {
				t.Fatal(err)
			}
			for _, status := range []string{"published", "draft", "published"} {
				if _, err := entries.SetStatus(t.Context(), entry.ID, status); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := entries.Delete(t.Context(), entry.ID, nil); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"en": "https://site.example.test/", "de": "https://site.example.test/de/"}[home.Lang]
			got := []string{}
			for _, d := range deliveries(t, pool) {
				got = append(got, d.Args.Event)
				if d.Payload["url"] != want {
					t.Errorf("%s url = %v, want %s", d.Args.Event, d.Payload["url"], want)
				}
			}
			if events := []string{content.EventPublished, content.EventUnpublished, content.EventPublished, content.EventDeleted}; !slices.Equal(got, events) {
				t.Errorf("events = %v, want %v", got, events)
			}
		})
	}
}

func TestDeliveryInASwitchedOffLanguageNeverNamesTheSiteHomepage(t *testing.T) {
	pool := testdb.Open(t)
	createEndpoint(t, testStore(t, pool, false), "https://a.example.test/hook", Events...)
	testdb.RemoveLanguages(t, pool, "de")
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, active) VALUES ('de', 'de', false)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	entries := content.NewStore(pool, noopPublic{}).WithEntryEvents(NewNotifier(insertOnlyClient(t, pool), "https://site.example.test/"))
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	for _, tc := range []struct{ name, slug, want string }{
		{"chosen in the settings", "ueber", "https://site.example.test/de/ueber/"},
		{"with slug home", "home", "https://site.example.test/de/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pool.Exec(t.Context(), `DELETE FROM river_job`); err != nil {
				t.Fatal(err)
			}
			entry, err := entries.Create(t.Context(), content.Input{Type: "page", Slug: tc.slug, Lang: "de", Title: "Start"}, editor)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('de', $1)
				ON CONFLICT (lang) DO UPDATE SET home_entry_id = EXCLUDED.home_entry_id`, entry.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := entries.SetStatus(t.Context(), entry.ID, "published"); err != nil {
				t.Fatal(err)
			}
			if _, err := entries.Delete(t.Context(), entry.ID, nil); err != nil {
				t.Fatal(err)
			}
			got := deliveries(t, pool)
			if len(got) != 2 {
				t.Fatalf("deliveries = %d, want one for the publish and one for the delete", len(got))
			}
			for _, d := range got {
				if d.Payload["url"] != tc.want {
					t.Errorf("%s url = %v, want %s", d.Args.Event, d.Payload["url"], tc.want)
				}
			}
		})
	}
}

func TestDeliverySignsLikeTheDeployHook(t *testing.T) {
	pool := testdb.Open(t)
	recv := newReceiver(t, http.StatusNoContent)
	endpoint := createEndpoint(t, testStore(t, pool, true), recv.srv.URL+"/hook", content.EventPublished)
	seed := make([]byte, ed25519.SeedSize)
	key, err := botauth.ParseKey(base64.StdEncoding.EncodeToString(seed))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := botauth.NewSigner(key, "https://cms.example.test")
	if err != nil {
		t.Fatal(err)
	}
	w := &Worker{pool: pool, http: recv.srv.Client(), signer: signer, secrets: testSecrets(t)}

	job := testJob(42, endpoint.ID)
	if err := w.Work(t.Context(), job); err != nil {
		t.Fatalf("Work: %v", err)
	}
	recv.mu.Lock()
	h, body := recv.header, string(recv.body)
	recv.mu.Unlock()
	if body != string(job.Args.Payload) {
		t.Errorf("body = %s, want the queued payload", body)
	}
	ts := h.Get("X-CMS-Timestamp")
	if got, want := h.Get("X-CMS-Timestamp-Signature"), hmacHex(testSecret, ts+".", body); ts == "" || got != want {
		t.Errorf("timestamp signature = %q (ts %q), want %q", got, ts, want)
	}
	if got, want := h.Get("X-CMS-Signature"), hmacHex(testSecret, body); got != want {
		t.Errorf("body signature = %q, want %q", got, want)
	}
	if h.Get("X-CMS-Event") != content.EventPublished || h.Get("X-CMS-Delivery") != "42" {
		t.Errorf("event headers = %q, %q", h.Get("X-CMS-Event"), h.Get("X-CMS-Delivery"))
	}
	if !strings.Contains(h.Get("Signature-Agent"), "cms.example.test") || h.Get("Signature") == "" {
		t.Errorf("Web Bot Auth headers missing: agent %q", h.Get("Signature-Agent"))
	}
	if o := lastOutcome(t, pool, endpoint.ID); o.status == nil || *o.status != http.StatusNoContent || o.err != "" || o.at == nil {
		t.Errorf("recorded outcome = %+v, want 204 with no error", o)
	}
}

func TestDeliveryRefusesPrivateAddresses(t *testing.T) {
	pool := testdb.Open(t)
	recv := newReceiver(t, http.StatusOK)
	endpoint := createEndpoint(t, testStore(t, pool, true), recv.srv.URL+"/hook", content.EventPublished)
	w := NewWorker(pool, nil, testSecrets(t), false)

	err := w.Work(t.Context(), testJob(1, endpoint.ID))
	if err == nil || !strings.Contains(err.Error(), "non-public address") {
		t.Fatalf("Work to %s = %v, want a non-public address refusal", recv.srv.URL, err)
	}
	if n := recv.hits.Load(); n != 0 {
		t.Errorf("receiver on loopback got %d requests, want 0", n)
	}
	o := lastOutcome(t, pool, endpoint.ID)
	if o.status != nil || !strings.Contains(o.err, "non-public address") || strings.Contains(o.err, recv.srv.URL) {
		t.Errorf("recorded outcome = %+v, want no status and a refusal without the URL", o)
	}
}

func TestDeliveryRefusesNameResolvingToPrivateAddress(t *testing.T) {
	pool := testdb.Open(t)
	recv := newReceiver(t, http.StatusOK)
	_, port, _ := strings.Cut(strings.TrimPrefix(recv.srv.URL, "https://"), ":")
	endpoint := createEndpoint(t, testStore(t, pool, true), "https://localhost:"+port+"/hook", content.EventPublished)

	err := NewWorker(pool, nil, testSecrets(t), false).Work(t.Context(), testJob(1, endpoint.ID))
	if err == nil || !strings.Contains(err.Error(), "non-public address") {
		t.Fatalf("Work to localhost = %v, want a non-public address refusal", err)
	}
	if n := recv.hits.Load(); n != 0 {
		t.Errorf("receiver got %d requests, want 0", n)
	}
}

func TestDeliveryAllowsPrivateAddressesWhenConfigured(t *testing.T) {
	pool := testdb.Open(t)
	recv := newReceiver(t, http.StatusOK)
	endpoint := createEndpoint(t, testStore(t, pool, true), recv.srv.URL+"/hook", content.EventPublished)

	// The test server's certificate is self-signed, so the handshake fails
	// after the dial; what matters is that the dial was not refused.
	err := NewWorker(pool, nil, testSecrets(t), true).Work(t.Context(), testJob(1, endpoint.ID))
	if err == nil || strings.Contains(err.Error(), "non-public address") {
		t.Fatalf("Work to %s = %v, want a TLS failure, not a non-public address refusal", recv.srv.URL, err)
	}
}

func TestDeliveryForRemovedEndpointIsDropped(t *testing.T) {
	pool := testdb.Open(t)
	w := NewWorker(pool, nil, testSecrets(t), false)
	if err := w.Work(t.Context(), testJob(1, uuid.New())); err != nil {
		t.Fatalf("Work for a removed endpoint = %v, want nil so River does not retry", err)
	}
}

func TestFailedDeliveryIsRetriedByRiver(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	recv := newReceiver(t, http.StatusInternalServerError, http.StatusOK)
	endpoint := createEndpoint(t, testStore(t, pool, true), recv.srv.URL+"/hook", content.EventPublished)

	workers := river.NewWorkers()
	river.AddWorker(workers, &Worker{pool: pool, http: recv.srv.Client(), secrets: testSecrets(t)})
	jobs, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:            map[string]river.QueueConfig{"webhooks": {MaxWorkers: 1}},
		Workers:           workers,
		FetchPollInterval: 100 * time.Millisecond,
		TestOnly:          true,
	})
	if err != nil {
		t.Fatal(err)
	}
	completed, cancelSub := jobs.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed)
	defer cancelSub()
	if err := jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = jobs.Stop(stopCtx)
	})

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	notifier := NewNotifier(jobs, "https://site.example.test")
	if err := notifier.EntryEventTx(ctx, tx, content.EventPublished,
		content.Entry{ID: uuid.New(), Type: "post", Lang: "en", Slug: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	sawFailure := false
	deadline := time.After(30 * time.Second)
	for {
		select {
		case ev := <-completed:
			if ev.Kind == river.EventKindJobFailed {
				sawFailure = true
				if o := lastOutcome(t, pool, endpoint.ID); o.status == nil || *o.status != http.StatusInternalServerError ||
					!strings.Contains(o.err, "500") {
					t.Errorf("outcome after failed attempt = %+v, want 500", o)
				}
				continue
			}
			if !sawFailure || ev.Job.Attempt != 2 || recv.hits.Load() != 2 {
				t.Fatalf("completed on attempt %d after %d requests (failure seen %v), want a retry after one failure",
					ev.Job.Attempt, recv.hits.Load(), sawFailure)
			}
			if o := lastOutcome(t, pool, endpoint.ID); o.status == nil || *o.status != http.StatusOK || o.err != "" {
				t.Errorf("outcome after retry = %+v, want 200 with no error", o)
			}
			return
		case <-deadline:
			t.Fatalf("no successful retry within 30s; %d requests", recv.hits.Load())
		}
	}
}

func TestScheduledPublishQueuesDeliveries(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	endpoint := createEndpoint(t, testStore(t, pool, false), "https://a.example.test/hook", content.EventPublished)
	id := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, publish_at, scheduled_by)
		VALUES ($1, 'page', 'about', 'en', $1, 'About', 'scheduled', now() - interval '1 minute', $2)`, id, testdb.User(t, pool, "editor")); err != nil {
		t.Fatal(err)
	}
	notifier := NewNotifier(insertOnlyClient(t, pool), "https://site.example.test")
	w := scheduler.NewWorker(pool, noopPublic{}).WithEntryEvents(notifier)
	if err := w.Work(ctx, &river.Job[scheduler.PublishDueArgs]{JobRow: &rivertype.JobRow{}}); err != nil {
		t.Fatalf("scheduler Work: %v", err)
	}
	got := deliveries(t, pool)
	if len(got) != 1 || got[0].Args.EndpointID != endpoint.ID || got[0].Payload["entry_id"] != id.String() ||
		got[0].Payload["url"] != "https://site.example.test/about/" {
		t.Fatalf("scheduled publish queued %+v, want one entry.published delivery", got)
	}
}

package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/backups"
	"gocms/api/internal/comments"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/sitecache"
)

const commentFormSiteKey = "comment form test site key"

func commentFormEntry(t *testing.T, pool *pgxpool.Pool, slug string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'post', $2, 'en', $3, 'published', $2, now())`, id, slug, uuid.New()); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	return id
}

func openCommentForm(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, comments) VALUES (true, '{"enabled": true, "types": ["post"], "blocked_words": ["casino"]}')
		ON CONFLICT (id) DO UPDATE SET comments = EXCLUDED.comments`); err != nil {
		t.Fatalf("open comments: %v", err)
	}
}

func commentFormApp(t *testing.T) (*fiber.App, *pgxpool.Pool, *comments.TokenSigner, *time.Time) {
	t.Helper()
	now := time.Now().Add(-time.Minute)
	signer := comments.NewTokenSigner("comment form test secret")
	signer.Now = func() time.Time { return now }
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.SiteKey = commentFormSiteKey
		d.CommentTokens = signer
	})
	return app, pool, signer, &now
}

func formRequest(t *testing.T, app *fiber.App, method, path string, values url.Values, key string) (int, []byte, http.Header) {
	t.Helper()
	var body io.Reader
	if values != nil {
		body = strings.NewReader(values.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	if values != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if key != "" {
		req.Header.Set(sitecache.SiteKeyHeader, key)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, raw, resp.Header
}

func formToken(t *testing.T, app *fiber.App, entryID uuid.UUID, replyTo *uuid.UUID) string {
	t.Helper()
	path := "/api/internal/comments/form/" + entryID.String()
	if replyTo != nil {
		path += "?reply_to=" + replyTo.String()
	}
	status, raw, header := formRequest(t, app, http.MethodGet, path, nil, commentFormSiteKey)
	if status != http.StatusOK {
		t.Fatalf("form status = %d body %s, want 200", status, raw)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("form Cache-Control = %q, want no-store", got)
	}
	var decoded struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Data.Token == "" {
		t.Fatalf("form response %s: %v", raw, err)
	}
	return decoded.Data.Token
}

func submitComment(t *testing.T, app *fiber.App, entryID uuid.UUID, values url.Values) (int, []byte, http.Header) {
	t.Helper()
	return formRequest(t, app, http.MethodPost, "/api/internal/comments/submit/"+entryID.String(), values, commentFormSiteKey)
}

func validSubmission(token string) url.Values {
	return url.Values{
		"token":   {token},
		"name":    {"A visitor"},
		"email":   {"writer@example.com"},
		"body":    {"A thoughtful comment"},
		"website": {""},
	}
}

func TestCommentFormAndSubmitNeedTheSiteKey(t *testing.T) {
	app, pool, _, _ := commentFormApp(t)
	entryID := commentFormEntry(t, pool, "form-needs-key")
	openCommentForm(t, pool)
	for _, key := range []string{"", "forged"} {
		if status, _, _ := formRequest(t, app, http.MethodGet, "/api/internal/comments/form/"+entryID.String(), nil, key); status != http.StatusNotFound {
			t.Fatalf("form with key %q status = %d, want 404", key, status)
		}
		if status, _, _ := formRequest(t, app, http.MethodPost, "/api/internal/comments/submit/"+entryID.String(), validSubmission("x"), key); status != http.StatusNotFound {
			t.Fatalf("submit with key %q status = %d, want 404", key, status)
		}
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM comments`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("forged requests stored %d comments", count)
	}
}

func TestCommentFormIsClosedWithoutATokenSigner(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) { d.SiteKey = commentFormSiteKey })
	entryID := commentFormEntry(t, pool, "form-no-signer")
	openCommentForm(t, pool)
	if status, _, _ := formRequest(t, app, http.MethodGet, "/api/internal/comments/form/"+entryID.String(), nil, commentFormSiteKey); status != http.StatusNotFound {
		t.Fatalf("form status = %d, want 404 without a signer", status)
	}
	if status, _, _ := formRequest(t, app, http.MethodPost, "/api/internal/comments/submit/"+entryID.String(), validSubmission("x"), commentFormSiteKey); status != http.StatusNotFound {
		t.Fatalf("submit status = %d, want 404 without a signer", status)
	}
}

func TestCommentSubmitMeetsTheRestoreFence(t *testing.T) {
	signer := comments.NewTokenSigner("comment form test secret")
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.SiteKey = commentFormSiteKey
		d.CommentTokens = signer
		d.Backups = backups.NewStore(d.Pool, nil, nil, backups.Config{})
	})
	entryID := commentFormEntry(t, pool, "form-during-restore")
	openCommentForm(t, pool)
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, fenced) VALUES ($1, 'restore', 'running', true)`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	values := validSubmission(signer.Sign(entryID, nil))
	status, raw, _ := submitComment(t, app, entryID, values)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("submit during restore = %d %s, want 503", status, raw)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM comments`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("restore-fenced submission stored %d comments", count)
	}
}

func TestCommentSubmitStoresPendingAndSpamWithTheSameAnswer(t *testing.T) {
	app, pool, _, clock := commentFormApp(t)
	entryID := commentFormEntry(t, pool, "form-submit-open")
	openCommentForm(t, pool)
	token := formToken(t, app, entryID, nil)
	*clock = clock.Add(4 * time.Second)
	status, accepted, _ := submitComment(t, app, entryID, validSubmission(token))
	if status != http.StatusOK {
		t.Fatalf("accepted status = %d body %s, want 200", status, accepted)
	}

	other := commentFormEntry(t, pool, "form-submit-spam")
	spamToken := formToken(t, app, other, nil)
	*clock = clock.Add(4 * time.Second)
	spamValues := validSubmission(spamToken)
	spamValues.Set("email", "spammer@example.com")
	spamValues.Set("website", "filled by a bot")
	spamStatus, spamAnswer, _ := submitComment(t, app, other, spamValues)
	if spamStatus != status || !bytes.Equal(spamAnswer, accepted) {
		t.Fatalf("spam answer = %d %s, accepted = %d %s; want identical", spamStatus, spamAnswer, status, accepted)
	}
	rows, err := pool.Query(t.Context(), `SELECT state FROM comments ORDER BY created_at`)
	if err != nil {
		t.Fatal(err)
	}
	var states []string
	for rows.Next() {
		var state string
		if err := rows.Scan(&state); err != nil {
			t.Fatal(err)
		}
		states = append(states, state)
	}
	rows.Close()
	if len(states) != 2 || states[0] != comments.StatePending || states[1] != comments.StateSpam {
		t.Fatalf("states = %v, want pending then spam", states)
	}
}

func TestCommentSubmitValidationTokenAndClosedEntryStoreNothing(t *testing.T) {
	app, pool, _, clock := commentFormApp(t)
	entryID := commentFormEntry(t, pool, "form-refusals")
	openCommentForm(t, pool)
	token := formToken(t, app, entryID, nil)
	*clock = clock.Add(4 * time.Second)

	bad := validSubmission(token)
	bad.Set("email", "not an address")
	status, raw, _ := submitComment(t, app, entryID, bad)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("bad email status = %d body %s, want 422", status, raw)
	}
	if !strings.Contains(string(raw), `"field":"email"`) {
		t.Fatalf("bad email response = %s, want the email field", raw)
	}

	changed := validSubmission(token + "x")
	if status, raw, _ := submitComment(t, app, entryID, changed); status != http.StatusConflict || !strings.Contains(string(raw), "comment_form_token") || strings.Contains(string(raw), `"token":`) {
		t.Fatalf("changed token = %d %s, want 409 comment_form_token without a new token", status, raw)
	}

	oldToken := formToken(t, app, entryID, nil)
	*clock = clock.Add(comments.FormTokenLifetime + time.Second)
	if status, raw, _ := submitComment(t, app, entryID, validSubmission(oldToken)); status != http.StatusConflict || !strings.Contains(string(raw), `"token":`) {
		t.Fatalf("old token = %d %s, want 409 with its successor", status, raw)
	}
	if status, raw, _ := submitComment(t, app, uuid.New(), validSubmission(oldToken)); status != http.StatusConflict || strings.Contains(string(raw), `"token":`) {
		t.Fatalf("old token of another entry = %d %s, want 409 without a successor", status, raw)
	}
	*clock = time.Now()

	if _, err := pool.Exec(t.Context(), `UPDATE entries SET comments_closed = true WHERE id = $1`, entryID); err != nil {
		t.Fatal(err)
	}
	closedToken := token
	if status, _, _ := submitComment(t, app, entryID, validSubmission(closedToken)); status != http.StatusNotFound {
		t.Fatalf("closed entry status = %d, want 404", status)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM comments`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("refused submissions stored %d comments", count)
	}
}

func TestCommentReplyToPendingIsNotStored(t *testing.T) {
	app, pool, signer, clock := commentFormApp(t)
	entryID := commentFormEntry(t, pool, "form-reply-pending")
	openCommentForm(t, pool)
	pending := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, name, body, state)
		VALUES ($1, $2, 'A visitor', 'Wait for moderation', 'pending')`, pending, entryID); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := formRequest(t, app, http.MethodGet, "/api/internal/comments/form/"+entryID.String()+"?reply_to="+pending.String(), nil, commentFormSiteKey); status != http.StatusNotFound {
		t.Fatalf("reply form status = %d, want 404", status)
	}
	// A token captured while the comment was approved must not store a reply after
	// moderation put it back into pending either.
	token := signer.Sign(entryID, &pending)
	*clock = clock.Add(4 * time.Second)
	if status, raw, _ := submitComment(t, app, entryID, validSubmission(token)); status != http.StatusNotFound {
		t.Fatalf("reply to pending status = %d body %s, want 404", status, raw)
	}
	var replies int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM comments WHERE parent_id = $1`, pending).Scan(&replies); err != nil {
		t.Fatal(err)
	}
	if replies != 0 {
		t.Fatalf("pending comment has %d replies, want none", replies)
	}
}

func TestCommentFormWritesNoPrivateInputToLogsOrResponses(t *testing.T) {
	previous := slog.Default()
	logs := &bytes.Buffer{}
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	app, pool, _, clock := commentFormApp(t)
	entryID := commentFormEntry(t, pool, "form-privacy")
	openCommentForm(t, pool)
	token := formToken(t, app, entryID, nil)
	*clock = clock.Add(4 * time.Second)
	values := validSubmission(token)
	values.Set("name", "Secret Person")
	values.Set("email", "secret.person@example.com")
	values.Set("body", "Secret body text")
	status, raw, _ := submitComment(t, app, entryID, values)
	if status != http.StatusOK {
		t.Fatalf("submit status = %d body %s", status, raw)
	}
	for _, private := range []string{"Secret Person", "secret.person@example.com", "Secret body text", token} {
		if bytes.Contains(raw, []byte(private)) {
			t.Fatalf("response leaks %q: %s", private, raw)
		}
		if strings.Contains(logs.String(), private) {
			t.Fatalf("log output leaks %q: %s", private, logs.String())
		}
	}
}

func TestCommentFormTargetIncludesTheEntryPublicPath(t *testing.T) {
	app, pool, _, _ := commentFormApp(t)
	openCommentForm(t, pool)
	entryID := commentFormEntry(t, pool, "form-path")
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	germanID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
		VALUES ($1, 'post', 'formular-pfad', 'de', $2, 'published', 'Formularpfad', now())`, germanID, uuid.New()); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		entry uuid.UUID
		want  string
	}{
		{entryID, "/blog/form-path/"},
		{germanID, "/de/blog/formular-pfad/"},
	} {
		status, raw, _ := formRequest(t, app, http.MethodGet, "/api/internal/comments/form/"+tc.entry.String(), nil, commentFormSiteKey)
		if status != http.StatusOK {
			t.Fatalf("form status = %d body %s, want 200", status, raw)
		}
		var decoded struct {
			Data struct {
				Path string `json:"path"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("form response %s: %v", raw, err)
		}
		if decoded.Data.Path != tc.want {
			t.Fatalf("form path = %q, want %q", decoded.Data.Path, tc.want)
		}
	}
}

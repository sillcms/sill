package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

type exportedEntrySnapshot struct {
	Type             string
	Slug             string
	Lang             string
	TranslationGroup uuid.UUID
	Status           string
	Title            string
	Body             any
	SEO              any
	PublishedAt      string
	PublishAt        string
	Excerpt          string
	CommentsClosed   bool
	CoverMediaID     *uuid.UUID
}

func TestEntriesExportImportRoundTrip(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add German language: %v", err)
	}

	users := auth.NewStore(pool)
	author, err := users.CreateUser(ctx, "author@example.test", "Author", auth.RoleAdministrator)
	if err != nil {
		t.Fatalf("create author: %v", err)
	}
	store := content.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
	cover := uuid.New()
	addCover := func() {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO media (id, storage_key, filename, mime, size, sha256)
			VALUES ($1, 'cover.png', 'cover.png', 'image/png', 1, '')`, cover); err != nil {
			t.Fatalf("add cover media: %v", err)
		}
	}
	addCover()
	excerpt := "Stored custom excerpt"
	closed := true
	body := json.RawMessage(`[{"_type":"block","children":[{"_type":"span","text":"Hello"}]}]`)
	english, err := store.Create(ctx, content.Input{
		Type: "post", Slug: "hello", Lang: "en", Title: "Hello",
		Body: body, SEO: json.RawMessage(`{"description":"Hello description"}`),
		CoverMediaID: content.OptionalID{Set: true, ID: &cover}, Excerpt: &excerpt, CommentsClosed: &closed,
	}, &author)
	if err != nil {
		t.Fatalf("create English entry: %v", err)
	}
	if _, err := store.SetStatus(ctx, english.ID, "published"); err != nil {
		t.Fatalf("publish English entry: %v", err)
	}
	publishAt := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	german, err := store.Create(ctx, content.Input{
		Type: "post", Slug: "hallo", Lang: "de", TranslationGroup: &english.TranslationGroup, Title: "Hallo",
		Body: body, SEO: json.RawMessage(`{"description":"Hallo Beschreibung"}`), PublishAt: &publishAt,
	}, &author)
	if err != nil {
		t.Fatalf("create German entry: %v", err)
	}
	if german.Status != "draft" {
		t.Fatalf("German entry status = %q, want draft", german.Status)
	}

	var exported bytes.Buffer
	var stderr bytes.Buffer
	if code := Run([]string{"entries", "export"}, &exported, &stderr); code != 0 {
		t.Fatalf("entries export code = %d, stderr %q", code, stderr.String())
	}
	before := decodeExportedEntries(t, exported.Bytes())
	if len(before) != 2 {
		t.Fatalf("export wrote %d entries, want 2", len(before))
	}

	importFile := filepath.Join(t.TempDir(), "entries.jsonl")
	if err := os.WriteFile(importFile, exported.Bytes(), 0o600); err != nil {
		t.Fatalf("write export: %v", err)
	}
	testdb.Reset(t, pool)

	var importedOut bytes.Buffer
	stderr.Reset()
	addCover()
	if code := Run([]string{"entries", "import", importFile}, &importedOut, &stderr); code != 0 {
		t.Fatalf("entries import code = %d, stderr %q", code, stderr.String())
	}
	if strings.TrimSpace(importedOut.String()) != "imported 2 entries" {
		t.Errorf("entries import stdout = %q, want imported count", importedOut.String())
	}
	var jobs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`).Scan(&jobs); err != nil {
		t.Fatalf("count deploy jobs: %v", err)
	}
	if jobs == 0 {
		t.Error("importing a published entry queued no static_deploy job")
	}

	var reexported bytes.Buffer
	stderr.Reset()
	if code := Run([]string{"entries", "export"}, &reexported, &stderr); code != 0 {
		t.Fatalf("second entries export code = %d, stderr %q", code, stderr.String())
	}
	after := decodeExportedEntries(t, reexported.Bytes())
	if len(after) != 2 {
		t.Fatalf("second export wrote %d entries, want 2", len(after))
	}
	got := snapshotsByPath(t, after)
	want := snapshotsByPath(t, before)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip snapshots = %+v, want %+v", got, want)
	}
	for _, entry := range after {
		if entry.AuthorID != nil {
			t.Errorf("imported entry %s author_id = %s, want nil", entry.Slug, entry.AuthorID)
		}
	}
}

func decodeExportedEntries(t *testing.T, data []byte) []content.Entry {
	t.Helper()
	var entries []content.Entry
	for lineNumber, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var entry content.Entry
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("export line %d: %v", lineNumber+1, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func snapshotsByPath(t *testing.T, entries []content.Entry) map[string]exportedEntrySnapshot {
	t.Helper()
	out := make(map[string]exportedEntrySnapshot, len(entries))
	for _, entry := range entries {
		out[entry.Type+"/"+entry.Lang+"/"+entry.Slug] = exportedEntrySnapshot{
			Type:             entry.Type,
			Slug:             entry.Slug,
			Lang:             entry.Lang,
			TranslationGroup: entry.TranslationGroup,
			Status:           entry.Status,
			Title:            entry.Title,
			Body:             jsonValue(t, entry.Body),
			SEO:              jsonValue(t, entry.SEO),
			PublishedAt:      exportTime(entry.PublishedAt),
			PublishAt:        exportTime(entry.PublishAt),
			Excerpt:          entry.Excerpt,
			CommentsClosed:   entry.CommentsClosed,
			CoverMediaID:     entry.CoverMediaID,
		}
	}
	return out
}

func exportTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func jsonValue(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode embedded JSON: %v", err)
	}
	return value
}

func TestEntriesImportWithoutCoverMediaDropsCoverAndReportsIt(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	ctx := t.Context()

	input := `{"type":"post","slug":"no-cover","lang":"en","title":"No cover","excerpt":"Kept","cover_media_id":"` + uuid.NewString() + `"}` + "\n" +
		`{"type":"post","slug":"plain","lang":"en","title":"Plain"}` + "\n"
	importFile := filepath.Join(t.TempDir(), "entries.jsonl")
	if err := os.WriteFile(importFile, []byte(input), 0o600); err != nil {
		t.Fatalf("write import: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "import", importFile}, &stdout, &stderr); code != 0 {
		t.Fatalf("entries import code = %d, stderr %q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "imported 2 entries" {
		t.Errorf("entries import stdout = %q, want imported count", stdout.String())
	}
	if want := "1 entries imported without their cover image, which is not in this media library: post/en/no-cover\n"; stderr.String() != want {
		t.Errorf("entries import stderr = %q, want %q", stderr.String(), want)
	}
	var excerpt string
	var cover *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT excerpt, cover_media_id FROM entries WHERE slug = 'no-cover'`).Scan(&excerpt, &cover); err != nil {
		t.Fatalf("load imported entry: %v", err)
	}
	if excerpt != "Kept" || cover != nil {
		t.Errorf("imported entry excerpt %q cover %v, want the excerpt and no cover", excerpt, cover)
	}
}

func TestEntriesImportFailureLeavesNothingBehind(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	ctx := t.Context()

	input := strings.Join([]string{
		`{"type":"post","slug":"valid","lang":"en","status":"published","title":"Valid","published_at":"2020-01-01T00:00:00Z"}`,
		`{"type":"post","slug":"bad-language","lang":"zz","title":"Bad"}`,
	}, "\n") + "\n"
	importFile := filepath.Join(t.TempDir(), "entries.jsonl")
	if err := os.WriteFile(importFile, []byte(input), 0o600); err != nil {
		t.Fatalf("write import: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "import", importFile}, &stdout, &stderr); code == 0 {
		t.Fatalf("entries import code = 0, want failure; stdout %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "unknown language") {
		t.Errorf("entries import stderr = %q, want unknown language", stderr.String())
	}
	var entries, jobs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM entries`).Scan(&entries); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if entries != 0 {
		t.Errorf("failed import left %d entries, want 0", entries)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`).Scan(&jobs); err != nil {
		t.Fatalf("count deploy jobs: %v", err)
	}
	if jobs != 0 {
		t.Errorf("failed import left %d static_deploy jobs, want 0", jobs)
	}
}

func TestEntriesImportRerunReportsConflictWithoutChangingRows(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	ctx := t.Context()

	input := `{"type":"post","slug":"already-imported","lang":"en","title":"Imported"}` + "\n"
	importFile := filepath.Join(t.TempDir(), "entries.jsonl")
	if err := os.WriteFile(importFile, []byte(input), 0o600); err != nil {
		t.Fatalf("write import: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "import", importFile}, &stdout, &stderr); code != 0 {
		t.Fatalf("first entries import code = %d, stderr %q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"entries", "import", importFile}, &stdout, &stderr); code == 0 {
		t.Fatalf("rerun entries import code = 0, want conflict")
	}
	if !strings.Contains(stderr.String(), "already exists") {
		t.Errorf("rerun stderr = %q, want duplicate entry conflict", stderr.String())
	}
	var entries int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM entries`).Scan(&entries); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if entries != 1 {
		t.Errorf("rerun left %d entries, want the original 1", entries)
	}
}

func TestUserSetRoleAndUsersList(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	ctx := t.Context()
	users := auth.NewStore(pool)
	if _, err := users.CreateUser(ctx, "admin@example.test", "Admin", auth.RoleAdministrator); err != nil {
		t.Fatalf("create administrator: %v", err)
	}
	if _, err := users.CreateUser(ctx, "editor@example.test", "Editor", auth.RoleEditor); err != nil {
		t.Fatalf("create editor: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"user", "set-role", "editor@example.test", "author"}, &stdout, &stderr); code != 0 {
		t.Fatalf("user set-role code = %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "role: author\n") {
		t.Errorf("user set-role stdout = %q, want new role", stdout.String())
	}
	got, err := users.UserByEmail(ctx, "editor@example.test")
	if err != nil {
		t.Fatalf("load editor: %v", err)
	}
	if got.Role != auth.RoleAuthor {
		t.Errorf("editor role = %q, want %q", got.Role, auth.RoleAuthor)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"users", "list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("users list code = %d, stderr %q", code, stderr.String())
	}
	for _, want := range []string{"EMAIL", "admin@example.test", "editor@example.test", "author"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("users list stdout %q does not contain %q", stdout.String(), want)
		}
	}
}

func TestUserResetTwoFactorKeepsTheDaysOfAStoppedPasskey(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	t.Setenv("PASSKEYS_ENABLED", "true")
	t.Setenv("WEBAUTHN_RP_ID", "cms.example.test")
	t.Setenv("WEBAUTHN_ORIGINS", "https://cms.example.test")
	users := auth.NewStore(pool)
	u, err := users.CreateUser(t.Context(), "editor@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	off := time.Now().Add(-48 * time.Hour).UTC()
	if _, err := pool.Exec(t.Context(), `UPDATE two_factor_policy
		SET required_roles = '{editor}', grace_days = 14,
		required_since = jsonb_build_object('editor', now() - interval '10 days'), passkey_off_since = $1`, off); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key, created_at)
		VALUES ($1, $2, 'cms.example.test', $3, $4, $5)`, uuid.New(), u.ID, []byte("lost"), []byte("key"), off.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"user", "reset-two-factor", "editor@example.test"}, &stdout, &stderr); code != 0 {
		t.Fatalf("user reset-two-factor code = %d, stderr %q", code, stderr.String())
	}
	var kept *time.Time
	if err := pool.QueryRow(t.Context(), `SELECT method_off_since FROM users WHERE id = $1`, u.ID).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept == nil || kept.Sub(off) > time.Second || off.Sub(*kept) > time.Second {
		t.Fatalf("method_off_since after the reset = %v, want the passkey's stop at %s", kept, off.Format(time.RFC3339))
	}
}

func TestUserResetTwoFactor(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	users := auth.NewStore(pool)
	if err := users.ConfigureTwoFactor("test-only two-factor key", "Test CMS"); err != nil {
		t.Fatal(err)
	}
	u, err := users.CreateUser(t.Context(), "admin@example.test", "Admin", auth.RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.StartTwoFactorEnrollment(t.Context(), u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE user_totp SET enabled = true`); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"user", "reset-two-factor", "admin@example.test"}, &stdout, &stderr); code != 0 {
		t.Fatalf("user reset-two-factor code = %d, stderr %q", code, stderr.String())
	}
	status, err := users.TwoFactorStatus(t.Context(), u.ID)
	if err != nil || status.Enabled {
		t.Fatalf("status = %+v, %v; want two-step verification off", status, err)
	}
	// Someone whose only second step is a passkey they lost.
	if _, err := pool.Exec(t.Context(), `INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key)
		VALUES ($1, $1, 'localhost', 'lost', 'key')`, u.ID); err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{"user", "reset-two-factor", "admin@example.test"}, &stdout, &stderr); code != 0 {
		t.Fatalf("reset of a passkey code = %d, stderr %q", code, stderr.String())
	}
	var passkeys int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM passkey_credentials`).Scan(&passkeys); err != nil || passkeys != 0 {
		t.Fatalf("passkeys after the reset = %d, %v; want 0", passkeys, err)
	}
	if code := Run([]string{"user", "reset-two-factor", "admin@example.test"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "not enabled") {
		t.Errorf("second reset code = %d, stderr %q; want 1 and a not-enabled error", code, stderr.String())
	}
}

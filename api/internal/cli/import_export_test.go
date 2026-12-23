package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

// editAfterLines calls edit once with what was written so far, as soon as
// that reaches the given number of lines.
type editAfterLines struct {
	bytes.Buffer
	lines int
	edit  func(written []byte) error
}

func (w *editAfterLines) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if err != nil || w.edit == nil || bytes.Count(w.Bytes(), []byte("\n")) < w.lines {
		return n, err
	}
	edit := w.edit
	w.edit = nil
	return n, edit(w.Bytes())
}

func TestEntriesExportStableWhileEntriesAreEdited(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := content.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
	const total = 150
	items := make([]content.ImportEntry, total)
	for i := range items {
		items[i] = content.ImportEntry{Input: content.Input{
			Type: "post", Slug: fmt.Sprintf("entry-%03d", i), Lang: "en", Title: "Entry",
			Body: json.RawMessage(`[]`), SEO: json.RawMessage(`{}`),
		}}
	}
	if _, err := store.ImportEntries(ctx, items); err != nil {
		t.Fatalf("create entries: %v", err)
	}

	// Editing every entry the first page did not hold moves it ahead of the
	// rows already written in any newest-edit-first ordering.
	out := &editAfterLines{lines: 100, edit: func(written []byte) error {
		ids := []uuid.UUID{}
		for _, e := range decodeExportedEntries(t, written) {
			ids = append(ids, e.ID)
		}
		_, err := pool.Exec(ctx, `UPDATE entries SET title = 'Edited', updated_at = now() + interval '1 minute'
			WHERE NOT id = ANY($1)`, ids)
		return err
	}}
	if err := writeEntriesExport(ctx, store, "", out); err != nil {
		t.Fatalf("export: %v", err)
	}
	if out.edit != nil {
		t.Fatal("export finished before the first page was written")
	}
	seen := map[uuid.UUID]int{}
	for _, e := range decodeExportedEntries(t, out.Bytes()) {
		seen[e.ID]++
	}
	if len(seen) != total {
		t.Errorf("export holds %d distinct entries, want %d", len(seen), total)
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("entry %s exported %d times, want 1", id, n)
		}
	}
}

func TestEntriesImportQueuesWebhooksForPublishedEntries(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO webhook_endpoints (id, url, events, secret)
		VALUES ($1, 'https://hooks.example.test/in', ARRAY['entry.published'], 'secret')`, uuid.New()); err != nil {
		t.Fatalf("add webhook endpoint: %v", err)
	}
	lines := `{"type":"post","slug":"live","lang":"en","title":"Live","body":[],"seo":{},"status":"published"}
{"type":"post","slug":"kept-draft","lang":"en","title":"Draft","body":[],"seo":{},"status":"draft"}
`
	file := filepath.Join(t.TempDir(), "entries.jsonl")
	if err := os.WriteFile(file, []byte(lines), 0o600); err != nil {
		t.Fatalf("write import: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "import", file}, &stdout, &stderr); code != 0 {
		t.Fatalf("entries import code = %d, stderr %q", code, stderr.String())
	}
	var events []string
	rows, err := pool.Query(ctx, `SELECT args->>'event' FROM river_job WHERE kind = 'webhook_delivery'`)
	if err != nil {
		t.Fatalf("list webhook jobs: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var event string
		if err := rows.Scan(&event); err != nil {
			t.Fatalf("scan webhook job: %v", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list webhook jobs: %v", err)
	}
	if len(events) != 1 || events[0] != content.EventPublished {
		t.Errorf("queued webhook events = %q, want one %q for the published entry", events, content.EventPublished)
	}
}

func TestEntriesImportNamesSchedulesWithoutAUser(t *testing.T) {
	testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	file := filepath.Join(t.TempDir(), "entries.jsonl")
	line := `{"type":"post","slug":"later","lang":"en","title":"Later","body":[],"seo":{},"status":"scheduled","publish_at":"2099-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "import", file}, &stdout, &stderr); code != 0 {
		t.Fatalf("entries import code = %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "1 scheduled entries were imported without a user") {
		t.Errorf("stderr = %q, want the schedule named", stderr.String())
	}
}

// A required field that all translations share can come from the entry a line
// translates, which only the database or the rest of the file has.
func TestEntriesImportTakesRequiredSharedFieldFromTheSource(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	m := eventModel(t, model.Text("venue").Required(), model.Text("code").Required().NotTranslatable())
	declared := content.DeclaredModel
	content.DeclaredModel = func() *model.Model { return m }
	t.Cleanup(func() { content.DeclaredModel = declared })
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de'), ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	run := func(lines string, flags ...string) (int, string) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "entries.jsonl")
		if err := os.WriteFile(file, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		code := Run(append(append([]string{"entries", "import"}, flags...), file), &stdout, &stderr)
		return code, stderr.String()
	}
	line := func(lang, fields string, group uuid.UUID) string {
		return `{"type":"event","slug":"meetup","lang":"` + lang + `","title":"Meetup","translation_group":"` + group.String() + `","fields":` + fields + "}\n"
	}
	group := uuid.New()
	inOneFile := line("de", `{"venue":"Halle"}`, group) + line("en", `{"venue":"Hall","code":"A1"}`, group)
	for _, flags := range [][]string{{"--dry-run"}, nil} {
		if code, stderr := run(inOneFile, flags...); code != 0 {
			t.Fatalf("import %v with the source in the file = %d, %s", flags, code, stderr)
		}
	}
	if code, stderr := run(line("fr", `{"venue":"Salle"}`, group)); code != 0 {
		t.Fatalf("import with the source on the site = %d, %s", code, stderr)
	}
	var codes string
	if err := pool.QueryRow(t.Context(), `SELECT string_agg(lang || ':' || (fields ->> 'code'), ' ' ORDER BY lang) FROM entries`).Scan(&codes); err != nil {
		t.Fatal(err)
	}
	if codes != "de:A1 en:A1 fr:A1" {
		t.Errorf("imported codes = %q, want the source's for each language", codes)
	}

	if code, stderr := run(line("de", `{"code":"B2"}`, uuid.New()), "--dry-run"); code != 1 || !strings.Contains(stderr, "line 1: Venue is required") {
		t.Errorf("dry run without a required translatable field = %d, %s, want line 1 refused", code, stderr)
	}
	id := `{"id":"` + uuid.NewString() + `",`
	twice := strings.ReplaceAll(line("de", `{"venue":"Halle"}`, uuid.New())+line("fr", `{"venue":"Salle"}`, uuid.New()), `{"type"`, id+`"type"`)
	if code, stderr := run(twice, "--dry-run"); code != 1 || !strings.Contains(stderr, "line 2: the id is already used on line 1") {
		t.Errorf("dry run with a repeated id = %d, %s, want line 2 refused", code, stderr)
	}
	alone := strings.Replace(line("de", `{"venue":"Halle"}`, uuid.New()), "meetup", "alone", 1)
	if code, stderr := run(alone); code != 1 || !strings.Contains(stderr, "Code is required") {
		t.Errorf("import of a translation without its source = %d, %s, want the code to be required", code, stderr)
	}
}

func TestEntriesImportDryRunRefusesARepeatedUniqueValue(t *testing.T) {
	m := eventModel(t, model.Text("code").Unique().NotTranslatable())
	declared := content.DeclaredModel
	content.DeclaredModel = func() *model.Model { return m }
	t.Cleanup(func() { content.DeclaredModel = declared })
	line := func(slug, lang, fields string, group uuid.UUID) string {
		return `{"type":"event","slug":"` + slug + `","lang":"` + lang + `","title":"Meetup","translation_group":"` + group.String() + `","fields":` + fields + "}\n"
	}
	run := func(lines string) (int, string, string) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "entries.jsonl")
		if err := os.WriteFile(file, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		code := Run([]string{"entries", "import", "--dry-run", file}, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	repeated := line("one", "en", `{"code":"A1"}`, uuid.New()) + line("eins", "de", `{"code":"A1"}`, uuid.New()) +
		line("two", "en", `{"code":"A1"}`, uuid.New())
	if code, _, stderr := run(repeated); code != 1 || !strings.Contains(stderr, "line 3: Code is already used on line 1") {
		t.Errorf("dry run with a repeated unique value = %d, %s, want line 3 refused", code, stderr)
	}

	group := uuid.New()
	source := line("source", "en", `{"code":"A1"}`, group)
	translation := line("translation", "de", `{}`, group)
	other := line("other", "de", `{"code":"A1"}`, uuid.New())
	if code, _, stderr := run(source + translation + other); code != 1 || !strings.Contains(stderr, "line 3: Code is already used on line 2") {
		t.Errorf("dry run with an inherited repeated unique value = %d, %s, want line 3 refused", code, stderr)
	}
	early := line("one", "en", `{"code":"A1"}`, uuid.New()) + line("two", "en", `{"code":"A1"}`, uuid.New()) + "{\n"
	if code, _, stderr := run(early); code != 1 || !strings.Contains(stderr, "line 2: Code is already used on line 1") {
		t.Errorf("dry run with a repeated value before a broken line = %d, %s, want line 2 refused", code, stderr)
	}
	free := line("free", "de", `{"code":"B2"}`, uuid.New())
	if code, stdout, stderr := run(translation + source + free); code != 0 || !strings.Contains(stdout, "validated 3 entries") {
		t.Errorf("dry run with distinct unique values = %d, %s %s, want the file to pass", code, stdout, stderr)
	}
}

package content_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func paragraphs(texts ...string) json.RawMessage {
	blocks := make([]map[string]any, 0, len(texts))
	for _, text := range texts {
		blocks = append(blocks, map[string]any{"_type": "block", "children": []any{map[string]any{"_type": "span", "text": text}}})
	}
	raw, _ := json.Marshal(blocks)
	return raw
}

func changeList(changes []content.BlockChange) [][3]any {
	out := [][3]any{}
	for _, c := range changes {
		var index, recorded any
		if c.Index != nil {
			index = *c.Index
		}
		if c.RecordedIndex != nil {
			recorded = *c.RecordedIndex
		}
		out = append(out, [3]any{c.Change, index, recorded})
	}
	return out
}

func TestTranslationAlignmentMarksSourceChangesSinceRecorded(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := translationAuthor(t, pool)

	sourceIn := validInput("aligned-source", "en")
	sourceIn.Body = paragraphs("One", "Two", "Three")
	source, err := store.Create(t.Context(), sourceIn, editor)
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	in := validInput("aligned-translation", "de")
	in.TranslationGroup = &source.TranslationGroup
	// The third paragraph is still the source's text, so it is not translated.
	in.Body = paragraphs("Eins", "Zwei", "Three")
	translated, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatalf("create translation: %v", err)
	}

	a, err := store.TranslationAlignment(t.Context(), translated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.SourceEntryID != source.ID || a.ParagraphsTotal != 3 || a.ParagraphsTranslated != 2 {
		t.Fatalf("source/progress = %s %d of %d, want %s 2 of 3", a.SourceEntryID, a.ParagraphsTranslated, a.ParagraphsTotal, source.ID)
	}
	if a.RecordedSourceVersion == nil || *a.RecordedSourceVersion != source.Version || a.TitleChanged || len(a.ChangedBlocks) != 0 {
		t.Fatalf("right after create: recorded=%v title_changed=%v changes=%v, want %d/false/none",
			a.RecordedSourceVersion, a.TitleChanged, a.ChangedBlocks, source.Version)
	}

	sourceIn.Title = "Hello again"
	sourceIn.Body = paragraphs("One", "Two, revised", "Three", "Four")
	changed, err := store.Update(t.Context(), source.ID, sourceIn, editor)
	if err != nil {
		t.Fatalf("update source: %v", err)
	}
	a, err = store.TranslationAlignment(t.Context(), translated.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := [][3]any{{content.BlockChanged, 1, 1}, {content.BlockAdded, 3, nil}}
	if got := changeList(a.ChangedBlocks); !reflect.DeepEqual(got, want) || !a.TitleChanged {
		t.Fatalf("after source edit: changes=%v title_changed=%v, want %v/true", got, a.TitleChanged, want)
	}
	if *a.RecordedSourceVersion != source.Version || a.SourceVersion != changed.Version || a.ParagraphsTotal != 4 {
		t.Fatalf("versions %d/%d total %d, want %d/%d total 4", *a.RecordedSourceVersion, a.SourceVersion, a.ParagraphsTotal, source.Version, changed.Version)
	}

	if _, err := store.MarkTranslationUpToDate(t.Context(), translated.ID, editor); err != nil {
		t.Fatalf("mark up to date: %v", err)
	}
	a, err = store.TranslationAlignment(t.Context(), translated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *a.RecordedSourceVersion != changed.Version || a.TitleChanged || len(a.ChangedBlocks) != 0 {
		t.Fatalf("after up to date: recorded=%d title_changed=%v changes=%v, want %d/false/none",
			*a.RecordedSourceVersion, a.TitleChanged, a.ChangedBlocks, changed.Version)
	}
}

func TestTranslationDoneRecordsTheSource(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, editor)

	in := validInput("source-entry", "en")
	in.Body = paragraphs("Rewritten")
	if _, err := store.Update(t.Context(), source.ID, in, editor); err != nil {
		t.Fatalf("update source: %v", err)
	}
	a, err := store.TranslationAlignment(t.Context(), translated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := changeList(a.ChangedBlocks); !reflect.DeepEqual(got, [][3]any{{content.BlockChanged, 0, 0}}) {
		t.Fatalf("before done: changes = %v", got)
	}

	done := validInput("translated-entry", "de")
	done.TranslationStatus = content.TranslationDone
	if _, err := store.Update(t.Context(), translated.ID, done, editor); err != nil {
		t.Fatalf("mark done: %v", err)
	}
	a, err = store.TranslationAlignment(t.Context(), translated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.ChangedBlocks == nil || len(a.ChangedBlocks) != 0 {
		t.Fatalf("after done: changes = %v, want none", a.ChangedBlocks)
	}
}

func TestTranslationAlignmentWithoutRecordedSourceOrSource(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, editor)

	if _, err := pool.Exec(t.Context(), `UPDATE entries SET source_version = NULL, source_title = NULL, source_body = NULL, source_seo = NULL, source_excerpt = NULL, source_cover_media_id = NULL WHERE id = $1`, translated.ID); err != nil {
		t.Fatal(err)
	}
	a, err := store.TranslationAlignment(t.Context(), translated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.RecordedSourceVersion != nil || a.ChangedBlocks != nil || a.TitleChanged {
		t.Fatalf("unrecorded: recorded=%v changes=%v title_changed=%v, want nil/nil/false", a.RecordedSourceVersion, a.ChangedBlocks, a.TitleChanged)
	}

	var verr content.ValidationError
	if _, err := store.TranslationAlignment(t.Context(), source.ID); !errors.As(err, &verr) {
		t.Fatalf("source entry: err = %v, want ValidationError", err)
	}
}

// A published source's working draft is what the side-by-side pane shows and
// what a new translation copies, so it is the source the alignment reads.
func TestTranslationAlignmentReadsTheSourceWorkingDraft(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := translationAuthor(t, pool)
	live, sourceIn := publishedEntry(t, store, editor, "draft-source-"+uuid.NewString()[:8])

	sourceIn.Body = paragraphs("Draft one")
	if _, err := store.Save(t.Context(), live.ID, sourceIn, editor, content.SaveOptions{IfVersion: live.Version}); err != nil {
		t.Fatalf("save source draft: %v", err)
	}
	in := validInput("draft-translation-"+uuid.NewString()[:8], "de")
	in.TranslationGroup = &live.TranslationGroup
	in.Body = paragraphs("Draft one")
	translated, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatalf("create translation: %v", err)
	}
	a, err := store.TranslationAlignment(t.Context(), translated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.ParagraphsTotal != 1 || a.ParagraphsTranslated != 0 {
		t.Fatalf("progress = %d of %d, want the copied draft paragraph untranslated (0 of 1)", a.ParagraphsTranslated, a.ParagraphsTotal)
	}
	if a.ChangedBlocks == nil || len(a.ChangedBlocks) != 0 || a.TitleChanged {
		t.Fatalf("changes = %v title_changed=%v, want none against the draft it was created from", a.ChangedBlocks, a.TitleChanged)
	}
}

// Every field whose change flags a translation outdated is recorded, so an
// edit to only one of them still says what changed.
func TestTranslationAlignmentReportsSEOExcerptAndCoverChanges(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := translationAuthor(t, pool)
	cover := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, width, height, alt, sha256, status)
		VALUES ($1, $2, 'f', 'image/png', 1, 640, 480, 'A cover', '', 'live')`, cover, "k/"+cover.String()); err != nil {
		t.Fatalf("create media: %v", err)
	}
	excerpt := "A new excerpt"
	for _, tc := range []struct {
		name string
		edit func(*content.Input)
		got  func(content.TranslationAlignment) bool
	}{
		{"seo", func(in *content.Input) { in.SEO = json.RawMessage(`{"title":"Hello","description":"New"}`) },
			func(a content.TranslationAlignment) bool { return a.SEOChanged }},
		{"excerpt", func(in *content.Input) { in.Excerpt = &excerpt },
			func(a content.TranslationAlignment) bool { return a.ExcerptChanged }},
		{"cover", func(in *content.Input) { in.CoverMediaID = content.OptionalID{Set: true, ID: &cover} },
			func(a content.TranslationAlignment) bool { return a.CoverChanged }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := uuid.NewString()[:8]
			sourceIn := validInput("meta-source-"+tok, "en")
			source, err := store.Create(t.Context(), sourceIn, editor)
			if err != nil {
				t.Fatalf("create source: %v", err)
			}
			in := validInput("meta-translation-"+tok, "de")
			in.TranslationGroup = &source.TranslationGroup
			translated, err := store.Create(t.Context(), in, editor)
			if err != nil {
				t.Fatalf("create translation: %v", err)
			}
			tc.edit(&sourceIn)
			if _, err := store.Update(t.Context(), source.ID, sourceIn, editor); err != nil {
				t.Fatalf("update source: %v", err)
			}
			a, err := store.TranslationAlignment(t.Context(), translated.ID)
			if err != nil {
				t.Fatal(err)
			}
			changed := [4]bool{a.TitleChanged, a.SEOChanged, a.ExcerptChanged, a.CoverChanged}
			n := 0
			for _, c := range changed {
				if c {
					n++
				}
			}
			if !tc.got(a) || n != 1 || len(a.ChangedBlocks) != 0 {
				t.Fatalf("title/seo/excerpt/cover changed = %v, blocks %v; want only %s", changed, a.ChangedBlocks, tc.name)
			}
		})
	}
}

func TestImportedTranslationRecordsItsSource(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	tok := uuid.NewString()[:8]
	group := uuid.New()
	translation := validInput("imported-de-"+tok, "de")
	translation.TranslationGroup = &group
	source := validInput("imported-en-"+tok, "en")
	source.TranslationGroup = &group
	// The translation comes first, before its source exists.
	if _, err := store.ImportEntries(t.Context(), []content.ImportEntry{{Input: translation}, {Input: source}}); err != nil {
		t.Fatalf("import: %v", err)
	}
	var id uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT id FROM entries WHERE translation_group = $1 AND lang = 'de'`, group).Scan(&id); err != nil {
		t.Fatal(err)
	}
	a, err := store.TranslationAlignment(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if a.RecordedSourceVersion == nil || a.ChangedBlocks == nil || len(a.ChangedBlocks) != 0 {
		t.Fatalf("imported translation: recorded=%v changes=%v, want the imported source recorded", a.RecordedSourceVersion, a.ChangedBlocks)
	}
}

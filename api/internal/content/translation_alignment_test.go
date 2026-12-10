package content_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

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

	if _, err := pool.Exec(t.Context(), `UPDATE entries SET source_version = NULL, source_title = NULL, source_body = NULL WHERE id = $1`, translated.ID); err != nil {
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

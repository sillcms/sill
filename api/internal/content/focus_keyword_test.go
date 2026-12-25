package content_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

func withKeyword(in content.Input, keyword string) content.Input {
	in.FocusKeyword = &keyword
	return in
}

func wantKeyword(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s has focus keyword %q, want %q", what, got, want)
	}
}

func TestFocusKeywordThroughDraftPublishAndRestore(t *testing.T) {
	f := newFieldsFixture(t)
	e := f.create(t, withKeyword(validInput("tea", "en"), " green tea "))
	wantKeyword(t, "created entry", e.FocusKeyword, "green tea")
	f.publish(t, e)

	// A save that does not send it keeps it.
	wantKeyword(t, "save without a keyword", f.save(t, e.ID, validInput("tea", "en")).FocusKeyword, "green tea")

	draft := f.save(t, e.ID, withKeyword(validInput("tea", "en"), "black tea"))
	wantKeyword(t, "working draft", draft.FocusKeyword, "black tea")
	live, err := f.Get(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantKeyword(t, "live entry under a draft", live.FocusKeyword, "green tea")
	if _, err := f.PublishDraft(t.Context(), e.ID, draft.Version, f.editor); err != nil {
		t.Fatal(err)
	}
	if live, err = f.Get(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	wantKeyword(t, "published draft", live.FocusKeyword, "black tea")

	revisions, err := f.ListRevisions(t.Context(), e.ID)
	if err != nil || len(revisions) == 0 {
		t.Fatalf("revisions = %d, %v, want one for the changed keyword", len(revisions), err)
	}
	r, err := f.GetRevision(t.Context(), e.ID, revisions[len(revisions)-1].ID)
	if err != nil {
		t.Fatal(err)
	}
	wantKeyword(t, "revision", r.FocusKeyword, "green tea")
	restored, err := f.RestoreRevision(t.Context(), e.ID, r.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	wantKeyword(t, "restored entry", restored.FocusKeyword, "green tea")

	wantKeyword(t, "cleared entry", f.save(t, e.ID, withKeyword(validInput("tea", "en"), " ")).FocusKeyword, "")
}

func TestFocusKeywordStaysThroughTypeChangeCopyAndPrune(t *testing.T) {
	f := newFieldsFixture(t)
	e := f.create(t, withKeyword(event("tea", "en", `{"venue":"Hall"}`), "green tea"))
	e = f.save(t, e.ID, validInput("tea", "en"))
	wantKeyword(t, "entry of another type", e.FocusKeyword, "green tea")
	copied, err := f.Duplicate(t.Context(), e.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	wantKeyword(t, "copy", copied.FocusKeyword, "green tea")
	if pruned, err := f.PruneOrphanedFields(t.Context()); err != nil || len(pruned) != 0 {
		t.Errorf("prune = %+v, %v, want nothing: the keyword is not an undeclared field", pruned, err)
	}
	if e, err = f.Get(t.Context(), e.ID); err != nil {
		t.Fatal(err)
	}
	wantKeyword(t, "entry after a prune", e.FocusKeyword, "green tea")
}

func TestFocusKeywordChecks(t *testing.T) {
	f := newFieldsFixture(t)
	in := validInput("tea", "en")
	_, err := f.Create(t.Context(), withKeyword(in, strings.Repeat("é", content.MaxFocusKeyword+1)), f.editor)
	wantRefused(t, "keyword of 101 characters", err, "focus_keyword", "at most 100")
	_, err = f.Create(t.Context(), withKeyword(in, "a\x00b"), f.editor)
	wantRefused(t, "keyword with a NUL", err, "focus_keyword", "valid text")
	in.Fields = json.RawMessage(`{"_focus_keyword":"tea"}`)
	_, err = f.Create(t.Context(), in, f.editor)
	wantRefused(t, "keyword sent as a custom field", err, "fields._focus_keyword", "not a field")
}

func TestFocusKeywordNeedsReadAccess(t *testing.T) {
	f := newFieldsFixture(t)
	e := f.create(t, withKeyword(validInput("tea", "en"), "green tea"))
	writer := &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesEditAny: true}}
	_, err := f.Save(t.Context(), e.ID, withKeyword(validInput("tea", "en"), "black tea"), writer, content.SaveOptions{})
	wantRefused(t, "keyword from a token that may not read", err, "focus_keyword", "entries:read")
	saved, err := f.Save(t.Context(), e.ID, validInput("tea", "en"), writer, content.SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wantKeyword(t, "answer to a token that may not read", saved.ForReader(writer).FocusKeyword, "")
	wantKeyword(t, "answer to an editor", saved.ForReader(f.editor).FocusKeyword, "green tea")
}

// A save of the translation status alone keeps a schedule and an approval, so
// a new keyword must not pass as one.
func TestFocusKeywordIsNotATranslationStatusSave(t *testing.T) {
	f := newFieldsFixture(t)
	e := f.publish(t, f.create(t, withKeyword(validInput("tea", "en"), "green tea")))
	in := withKeyword(validInput("tea", "en"), "black tea")
	in.TranslationStatus = "needs_review"
	wantKeyword(t, "save with a status", f.save(t, e.ID, in).FocusKeyword, "black tea")
}

func TestExportImportRoundTripsFocusKeyword(t *testing.T) {
	f := newFieldsFixture(t)
	f.create(t, withKeyword(event("tea", "en", `{"venue":"Hall"}`), "green tea"))
	var out bytes.Buffer
	if _, err := f.ExportJSONL(t.Context(), "", &out, nil, nil); err != nil {
		t.Fatal(err)
	}
	var line content.ExportedEntry
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatal(err)
	}
	wantKeyword(t, "export", line.FocusKeyword, "green tea")

	if _, err := f.pool.Exec(t.Context(), `DELETE FROM entries`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ImportEntries(t.Context(), []content.ImportEntry{{Status: "draft", Input: withKeyword(
		event("tea", "en", string(line.Fields)), line.FocusKeyword)}}); err != nil {
		t.Fatal(err)
	}
	list, err := f.ListAll(t.Context(), content.ListFilter{})
	if err != nil || len(list) != 1 {
		t.Fatalf("imported entries = %d, %v, want one", len(list), err)
	}
	wantKeyword(t, "imported entry", list[0].FocusKeyword, "green tea")
	wantFields(t, "imported fields", list[0].Fields, `{"venue":"Hall","level":"low"}`)
}

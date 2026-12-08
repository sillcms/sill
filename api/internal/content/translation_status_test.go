package content_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func ensureLanguage(t *testing.T, pool *pgxpool.Pool, code string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ($1, $1) ON CONFLICT (code) DO NOTHING`, code); err != nil {
		t.Fatalf("ensure %s language: %v", code, err)
	}
}

func translationAuthor(t *testing.T, pool *pgxpool.Pool) *auth.User {
	t.Helper()
	return &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
}

func createTranslationPair(t *testing.T, store *content.Store, author *auth.User) (content.Entry, content.Entry) {
	t.Helper()
	source, err := store.Create(t.Context(), validInput("source-entry", "en"), author)
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	in := validInput("translated-entry", "de")
	in.TranslationGroup = &source.TranslationGroup
	translated, err := store.Create(t.Context(), in, author)
	if err != nil {
		t.Fatalf("create translation: %v", err)
	}
	return source, translated
}

func TestSourceContentEditFlagsSiblingTranslations(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)

	in := validInput("source-entry", "en")
	in.Title = "Source changed"
	if _, err := store.Update(t.Context(), source.ID, in, author); err != nil {
		t.Fatalf("update source: %v", err)
	}

	got, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read translation: %v", err)
	}
	if !got.SourceChanged {
		t.Fatal("translation source_changed = false after source content edit, want true")
	}
	sourceAfter, err := store.Get(t.Context(), source.ID)
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	if sourceAfter.SourceChanged {
		t.Fatal("source entry source_changed = true, want false")
	}
}

func TestRepeatedSourceEditsBumpFlaggedTranslationVersion(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)

	firstEdit := validInput("source-entry", "en")
	firstEdit.Title = "First source change"
	if _, err := store.Update(t.Context(), source.ID, firstEdit, author); err != nil {
		t.Fatalf("first source edit: %v", err)
	}
	flagged, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read flagged translation: %v", err)
	}
	if !flagged.SourceChanged || flagged.Version != translated.Version+1 {
		t.Fatalf("after first source edit source_changed/version = %v/%d, want true/%d", flagged.SourceChanged, flagged.Version, translated.Version+1)
	}

	secondEdit := validInput("source-entry", "en")
	secondEdit.Title = "Second source change"
	if _, err := store.Update(t.Context(), source.ID, secondEdit, author); err != nil {
		t.Fatalf("second source edit: %v", err)
	}
	again, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read repeatedly flagged translation: %v", err)
	}
	if !again.SourceChanged || again.Version != flagged.Version+1 {
		t.Fatalf("after second source edit source_changed/version = %v/%d, want true/%d", again.SourceChanged, again.Version, flagged.Version+1)
	}
}

func TestSavingTranslationDoneClearsSourceChanged(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)

	sourceEdit := validInput("source-entry", "en")
	sourceEdit.Title = "Source changed"
	if _, err := store.Update(t.Context(), source.ID, sourceEdit, author); err != nil {
		t.Fatalf("update source: %v", err)
	}
	in := validInput("translated-entry", "de")
	in.TranslationStatus = content.TranslationDone
	updated, err := store.Update(t.Context(), translated.ID, in, author)
	if err != nil {
		t.Fatalf("save translation as done: %v", err)
	}
	if updated.TranslationStatus != content.TranslationDone {
		t.Fatalf("translation_status = %q, want done", updated.TranslationStatus)
	}
	if updated.SourceChanged {
		t.Fatal("source_changed = true after translation was saved as done, want false")
	}
}

func TestStatusOnlyPublishDoesNotFlagTranslations(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)

	if _, err := store.SetStatus(t.Context(), source.ID, "published"); err != nil {
		t.Fatalf("publish source: %v", err)
	}
	got, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read translation: %v", err)
	}
	if got.SourceChanged {
		t.Fatal("status-only publish set source_changed")
	}
}

func TestPublishingSourceDraftFlagsTranslationsWhenContentGoesLive(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)
	if _, err := store.SetStatus(t.Context(), source.ID, "published"); err != nil {
		t.Fatalf("publish source: %v", err)
	}

	in := validInput("source-entry", "en")
	in.Title = "Draft source change"
	saved, err := store.Update(t.Context(), source.ID, in, author)
	if err != nil {
		t.Fatalf("save source draft: %v", err)
	}
	got, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read translation after draft save: %v", err)
	}
	if got.SourceChanged {
		t.Fatal("unpublished source draft set source_changed")
	}
	if _, err := store.PublishDraft(t.Context(), source.ID, saved.Version, author); err != nil {
		t.Fatalf("publish source draft: %v", err)
	}
	got, err = store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read translation after draft publish: %v", err)
	}
	if !got.SourceChanged {
		t.Fatal("publishing a source content draft did not set source_changed")
	}
}

func TestTranslationContentEditDoesNotFlagSiblings(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	ensureLanguage(t, pool, "fr")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)
	frenchInput := validInput("french-entry", "fr")
	frenchInput.TranslationGroup = &source.TranslationGroup
	french, err := store.Create(t.Context(), frenchInput, author)
	if err != nil {
		t.Fatalf("create second translation: %v", err)
	}

	in := validInput("translated-entry", "de")
	in.Title = "German rewrite"
	if _, err := store.Update(t.Context(), translated.ID, in, author); err != nil {
		t.Fatalf("update translation: %v", err)
	}
	sourceAfter, err := store.Get(t.Context(), source.ID)
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	frenchAfter, err := store.Get(t.Context(), french.ID)
	if err != nil {
		t.Fatalf("read second translation: %v", err)
	}
	if sourceAfter.SourceChanged || frenchAfter.SourceChanged {
		t.Fatalf("editing a translation flagged siblings: source %v french %v, want both false", sourceAfter.SourceChanged, frenchAfter.SourceChanged)
	}
}

func TestSavingPublishedTranslationDoneClearsSourceChanged(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)
	if _, err := store.SetStatus(t.Context(), source.ID, "published"); err != nil {
		t.Fatalf("publish source: %v", err)
	}
	if _, err := store.SetStatus(t.Context(), translated.ID, "published"); err != nil {
		t.Fatalf("publish translation: %v", err)
	}
	sourceEdit := validInput("source-entry", "en")
	sourceEdit.Title = "Live source change"
	saved, err := store.Update(t.Context(), source.ID, sourceEdit, author)
	if err != nil {
		t.Fatalf("save source draft: %v", err)
	}
	if _, err := store.PublishDraft(t.Context(), source.ID, saved.Version, author); err != nil {
		t.Fatalf("publish source draft: %v", err)
	}
	flagged, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read flagged translation: %v", err)
	}
	if !flagged.SourceChanged {
		t.Fatal("translation was not flagged by the live source edit")
	}

	in := validInput("translated-entry", "de")
	in.TranslationStatus = content.TranslationDone
	updated, err := store.Update(t.Context(), translated.ID, in, author)
	if err != nil {
		t.Fatalf("save published translation as done: %v", err)
	}
	if updated.SourceChanged || updated.TranslationStatus != content.TranslationDone {
		t.Fatalf("published translation save = status %q source_changed %v, want done/false", updated.TranslationStatus, updated.SourceChanged)
	}
}

func TestTranslationStatusValidation(t *testing.T) {
	in := validInput("invalid-translation-status", "en")
	in.TranslationStatus = "machine"
	err := in.Validate()
	var verr content.ValidationError
	if !errors.As(err, &verr) || verr.Field != "translation_status" {
		t.Fatalf("validation error = %T %v, want translation_status ValidationError", err, err)
	}
}

func TestTranslationStatusesIncludeLanguagesWithoutEntries(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	ensureLanguage(t, pool, "fr")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)

	list, err := store.TranslationStatuses(t.Context(), source.TranslationGroup)
	if err != nil {
		t.Fatalf("translation statuses: %v", err)
	}
	byLang := map[string]content.TranslationProgress{}
	for _, item := range list {
		byLang[item.Lang] = item
	}
	if got := byLang["en"].TranslationStatus; got != content.TranslationInProgress {
		t.Fatalf("en translation_status = %q, want in_progress", got)
	}
	if got := byLang["de"].TranslationStatus; got != content.TranslationInProgress {
		t.Fatalf("de translation_status = %q, want in_progress", got)
	}
	if byLang["de"].EntryID == nil || *byLang["de"].EntryID != translated.ID {
		t.Fatalf("de entry_id = %v, want %s", byLang["de"].EntryID, translated.ID)
	}
	if got := byLang["fr"].TranslationStatus; got != content.TranslationNotStarted {
		t.Fatalf("fr translation_status = %q, want not_started", got)
	}
	if byLang["fr"].EntryID != nil {
		t.Fatalf("fr entry_id = %v, want nil", byLang["fr"].EntryID)
	}
}

func flagTranslationWithSourceEdit(t *testing.T, store *content.Store, source, translated content.Entry, author *auth.User) {
	t.Helper()
	in := validInput("source-entry", "en")
	in.Title = "Source changed"
	saved, err := store.Update(t.Context(), source.ID, in, author)
	if err != nil {
		t.Fatalf("edit source: %v", err)
	}
	if saved.HasDraft {
		if _, err := store.PublishDraft(t.Context(), source.ID, saved.Version, author); err != nil {
			t.Fatalf("publish source draft: %v", err)
		}
	}
	got, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read flagged translation: %v", err)
	}
	if !got.SourceChanged {
		t.Fatal("translation was not flagged by the source edit")
	}
}

func createPublishedFlaggedDoneTranslation(t *testing.T, store *content.Store, author *auth.User) content.Entry {
	t.Helper()
	source, translated := createTranslationPair(t, store, author)
	done := validInput("translated-entry", "de")
	done.TranslationStatus = content.TranslationDone
	if _, err := store.Update(t.Context(), translated.ID, done, author); err != nil {
		t.Fatalf("mark translation done: %v", err)
	}
	if _, err := store.SetStatus(t.Context(), source.ID, "published"); err != nil {
		t.Fatalf("publish source: %v", err)
	}
	if _, err := store.SetStatus(t.Context(), translated.ID, "published"); err != nil {
		t.Fatalf("publish translation: %v", err)
	}
	flagTranslationWithSourceEdit(t, store, source, translated, author)
	return translated
}

func TestTranslationContentSaveKeepsSourceChanged(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	source, translated := createTranslationPair(t, store, author)
	done := validInput("translated-entry", "de")
	done.TranslationStatus = content.TranslationDone
	if _, err := store.Update(t.Context(), translated.ID, done, author); err != nil {
		t.Fatalf("mark translation done: %v", err)
	}
	flagTranslationWithSourceEdit(t, store, source, translated, author)

	in := validInput("translated-entry", "de")
	in.Title = "German typo fix"
	updated, err := store.Update(t.Context(), translated.ID, in, author)
	if err != nil {
		t.Fatalf("save translation content: %v", err)
	}
	if !updated.SourceChanged {
		t.Fatal("content save cleared source_changed without translation_status done")
	}
}

func TestPublishingTranslationDraftKeepsSourceChanged(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	translated := createPublishedFlaggedDoneTranslation(t, store, author)

	in := validInput("translated-entry", "de")
	in.Title = "German draft fix"
	saved, err := store.Update(t.Context(), translated.ID, in, author)
	if err != nil {
		t.Fatalf("save translation draft: %v", err)
	}
	published, err := store.PublishDraft(t.Context(), translated.ID, saved.Version, author)
	if err != nil {
		t.Fatalf("publish translation draft: %v", err)
	}
	if !published.SourceChanged {
		t.Fatal("publishing a translation draft cleared source_changed")
	}
}

func TestUnpublishFoldingTranslationDraftKeepsSourceChanged(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	author := translationAuthor(t, pool)
	translated := createPublishedFlaggedDoneTranslation(t, store, author)

	in := validInput("translated-entry", "de")
	in.Title = "German draft fix"
	if _, err := store.Update(t.Context(), translated.ID, in, author); err != nil {
		t.Fatalf("save translation draft: %v", err)
	}
	if _, err := store.SetStatus(t.Context(), translated.ID, "private"); err != nil {
		t.Fatalf("unpublish translation: %v", err)
	}
	got, err := store.Get(t.Context(), translated.ID)
	if err != nil {
		t.Fatalf("read unpublished translation: %v", err)
	}
	if !got.SourceChanged {
		t.Fatal("unpublishing a translation with a draft cleared source_changed")
	}
}

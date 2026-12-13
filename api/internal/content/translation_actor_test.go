package content_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func stateFor(t *testing.T, store *content.Store, group uuid.UUID, lang string) content.TranslationProgress {
	t.Helper()
	list, err := store.TranslationStatuses(t.Context(), group)
	if err != nil {
		t.Fatalf("translation statuses: %v", err)
	}
	for _, item := range list {
		if item.Lang == lang {
			return item
		}
	}
	t.Fatalf("no %s state in %+v", lang, list)
	return content.TranslationProgress{}
}

func newEditor(t *testing.T, pool *pgxpool.Pool) *auth.User {
	t.Helper()
	return &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
}

func TestAppliedScheduledDraftCreditsTheScheduler(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	carol, bob, alice := newEditor(t, pool), newEditor(t, pool), newEditor(t, pool)
	_, translated := createTranslationPair(t, store, carol)
	if _, err := store.SetStatus(t.Context(), translated.ID, "published"); err != nil {
		t.Fatalf("publish translation: %v", err)
	}
	in := validInput("translated-entry", "de")
	in.Title = "Scheduled correction"
	if _, err := store.Update(t.Context(), translated.ID, in, bob); err != nil {
		t.Fatalf("draft edit: %v", err)
	}
	if _, err := store.ScheduleDraft(t.Context(), translated.ID, time.Now().Add(time.Hour), alice); err != nil {
		t.Fatalf("schedule draft: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, translated.ID); err != nil {
		t.Fatalf("make the draft due: %v", err)
	}
	if err := store.ApplyDueDraft(t.Context(), translated.ID); err != nil {
		t.Fatalf("apply due draft: %v", err)
	}

	de := stateFor(t, store, translated.TranslationGroup, "de")
	if de.Title != "Scheduled correction" {
		t.Fatalf("title = %q, want the applied draft's", de.Title)
	}
	if de.Translator == nil || de.Translator.ID != alice.ID {
		t.Fatalf("translator = %+v, want the scheduler %s", de.Translator, alice.ID)
	}
}

func TestUnpublishFoldingSourceDraftRecordsWhoFlagged(t *testing.T) {
	pool := testdb.Open(t)
	ensureLanguage(t, pool, "de")
	store := content.NewStore(pool, &testdb.Notifier{})
	bob, alice := newEditor(t, pool), newEditor(t, pool)
	source, translated := createTranslationPair(t, store, alice)
	if _, err := store.SetStatus(t.Context(), source.ID, "published"); err != nil {
		t.Fatalf("publish source: %v", err)
	}
	in := validInput("source-entry", "en")
	in.Title = "Source rewrite"
	if _, err := store.Update(t.Context(), source.ID, in, bob); err != nil {
		t.Fatalf("source draft edit: %v", err)
	}
	if de := stateFor(t, store, translated.TranslationGroup, "de"); de.SourceChanged {
		t.Fatal("a draft-only source edit flagged the translation")
	}

	if _, err := store.SetStatusAs(t.Context(), source.ID, "draft", nil, alice); err != nil {
		t.Fatalf("unpublish source: %v", err)
	}
	de := stateFor(t, store, translated.TranslationGroup, "de")
	if !de.SourceChanged || de.SourceChangedAt == nil {
		t.Fatalf("source_changed/at = %v/%v, want the folded draft to flag the translation", de.SourceChanged, de.SourceChangedAt)
	}
	if de.SourceChangedBy == nil || de.SourceChangedBy.ID != alice.ID {
		t.Fatalf("source_changed_by = %+v, want %s who unpublished", de.SourceChangedBy, alice.ID)
	}
}

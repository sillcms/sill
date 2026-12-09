package terms_test

import (
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func TestTermAddressWritesWaitForLanguageMove(t *testing.T) {
	pool := testdb.Open(t)
	addLanguage(t, pool, "de")
	store := terms.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	gone := createTerm(t, store, validInput(uniqueSlug("gone"), "en"))
	source := createTerm(t, store, validInput(uniqueSlug("source"), "en"))
	cases := []struct {
		name  string
		write func() error
	}{
		{"create", func() error {
			_, err := store.Create(ctx, validInput(uniqueSlug("new"), "en"))
			return err
		}},
		{"bulk delete", func() error {
			return store.BulkDelete(ctx, []uuid.UUID{gone.ID}, false)
		}},
		{"bulk translate", func() error {
			_, err := store.BulkTranslate(ctx, []uuid.UUID{source.ID}, "de")
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx := testdb.BeginLanguageWrite(t, pool)
			done := make(chan error, 1)
			go func() { done <- tc.write() }()
			testdb.WaitForLanguageLock(t, pool, done)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

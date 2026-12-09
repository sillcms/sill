package content_test

import (
	"errors"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/redirects"
	"gocms/api/internal/testdb"
)

func TestPageSlugWaitsForLanguagePrefixWrite(t *testing.T) {
	pool := testdb.Open(t)
	testdb.RemoveLanguages(t, pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "sv") })
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	tx := testdb.BeginLanguageWrite(t, pool)
	if _, err := tx.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('sv', 'sv')`); err != nil {
		t.Fatal(err)
	}

	in := validInput("sv", "en")
	in.Type = "page"
	created := make(chan error, 1)
	go func() {
		_, err := store.Create(ctx, in, editor)
		created <- err
	}()
	testdb.WaitForLanguageLock(t, pool, created)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	var v content.ValidationError
	if err := <-created; !errors.As(err, &v) || v.Field != "slug" {
		t.Fatalf("create after the language committed: err = %v, want a slug validation error", err)
	}
}

func TestDraftPublishWaitsForLanguageMove(t *testing.T) {
	pool := testdb.Open(t)
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de") })
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de')
		ON CONFLICT (code) DO UPDATE SET url_prefix = 'de', active = true`); err != nil {
		t.Fatal(err)
	}
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	e, err := store.Create(ctx, validInput("old", "de"), editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetStatus(ctx, e.ID, "published"); err != nil {
		t.Fatal(err)
	}
	e, err = store.Update(ctx, e.ID, validInput("new", "de"), nil)
	if err != nil {
		t.Fatal(err)
	}

	// A language move from /de/ to /deu/ in progress: it has read the entry
	// at its old slug and not yet committed.
	tx := testdb.BeginLanguageWrite(t, pool)
	before, err := redirects.ActiveLanguages(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE languages SET url_prefix = 'deu' WHERE code = 'de'`); err != nil {
		t.Fatal(err)
	}
	after, err := redirects.ActiveLanguages(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}

	published := make(chan error, 1)
	go func() {
		_, err := store.PublishDraft(ctx, e.ID, e.Version, nil)
		published <- err
	}()
	testdb.WaitForLanguageLock(t, pool, published)
	if err := redirects.RecordLanguageMoveTx(ctx, tx, before, after); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-published; err != nil {
		t.Fatal(err)
	}

	for _, source := range []string{"/de/blog/old/", "/deu/blog/old/"} {
		var target string
		if err := pool.QueryRow(ctx, `SELECT target FROM redirects WHERE source_path = $1`, source).Scan(&target); err != nil {
			t.Fatalf("redirect at %s: %v", source, err)
		}
		if target != "/deu/blog/new/" {
			t.Errorf("redirect at %s = %q, want /deu/blog/new/", source, target)
		}
	}
}

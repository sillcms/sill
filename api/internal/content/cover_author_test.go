package content

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func newTestMedia(t *testing.T, pool *pgxpool.Pool, mime, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, width, height, alt, sha256, status)
		VALUES ($1, $2, 'f', $3, 1, 640, 480, 'A cover', '', $4)`, id, "k/"+id.String(), mime, status); err != nil {
		t.Fatalf("create media: %v", err)
	}
	return id
}

func wantField(t *testing.T, err error, field string) {
	t.Helper()
	var ve ValidationError
	if !errors.As(err, &ve) || ve.Field != field {
		t.Fatalf("error = %v, want a validation error on %s", err, field)
	}
}

func TestInputCoverMediaIDTellsOmittedFromNull(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		body   string
		wantOK bool
		wantID *uuid.UUID
	}{
		{`{}`, false, nil},
		{`{"cover_media_id": null}`, true, nil},
		{`{"cover_media_id": "` + id.String() + `"}`, true, &id},
	} {
		var in Input
		if err := json.Unmarshal([]byte(tc.body), &in); err != nil {
			t.Fatalf("%s: %v", tc.body, err)
		}
		if in.CoverMediaID.Set != tc.wantOK || !sameID(in.CoverMediaID.ID, tc.wantID) {
			t.Errorf("%s: got set=%v id=%v", tc.body, in.CoverMediaID.Set, in.CoverMediaID.ID)
		}
	}
}

func TestEntryCoverExcerptAndAuthor(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()
	editor := newTestUser(t, pool, auth.RoleEditor)
	writer := newTestUser(t, pool, auth.RoleAuthor)
	avatar := newTestMedia(t, pool, "image/png", "live")
	if _, err := pool.Exec(ctx, `UPDATE users SET display_name = 'Writer W', avatar_media_id = $2 WHERE id = $1`, writer.ID, avatar); err != nil {
		t.Fatal(err)
	}
	cover := newTestMedia(t, pool, "image/jpeg", "live")
	excerpt := "Short summary"

	e, err := store.Create(ctx, Input{Type: "post", Slug: "cover-" + token(), Lang: "en", Title: "T",
		CoverMediaID: OptionalID{Set: true, ID: &cover}, Excerpt: &excerpt, AuthorID: &writer.ID}, editor)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := store.GetForEdit(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cover != nil || got.Author != nil {
		t.Fatalf("GetForEdit loaded admin details: %+v %+v", got.Cover, got.Author)
	}
	if got, err = store.WithDetails(ctx, got); err != nil {
		t.Fatal(err)
	}
	if got.Excerpt != excerpt || got.Cover == nil || got.Cover.ID != cover || got.Cover.URL != "/media/k/"+cover.String() ||
		got.Cover.Alt != "A cover" || got.Cover.Width == nil || *got.Cover.Width != 640 {
		t.Fatalf("cover/excerpt = %q %+v", got.Excerpt, got.Cover)
	}
	if got.Author == nil || got.Author.ID != writer.ID || got.Author.Name != "Writer W" ||
		got.Author.AvatarURL == nil || *got.Author.AvatarURL != "/media/k/"+avatar.String() {
		t.Fatalf("author = %+v", got.Author)
	}
	list, err := store.ListAll(ctx, ListFilter{Q: e.Slug})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Cover == nil || list[0].Author == nil || list[0].Author.Name != "Writer W" {
		t.Fatalf("list = %+v", list)
	}

	base := Input{Type: "post", Slug: e.Slug, Lang: "en", Title: "T2"}
	kept, err := store.Update(ctx, e.ID, base, writer)
	if err != nil {
		t.Fatalf("update without the fields: %v", err)
	}
	if kept.Excerpt != excerpt || !sameID(kept.CoverMediaID, &cover) || !sameID(kept.AuthorID, &writer.ID) {
		t.Fatalf("omitted fields changed: %+v", kept)
	}
	clear := base
	clear.CoverMediaID = OptionalID{Set: true}
	cleared, err := store.Update(ctx, e.ID, clear, writer)
	if err != nil {
		t.Fatalf("clear cover: %v", err)
	}
	if cleared.CoverMediaID != nil || cleared.Cover != nil {
		t.Fatalf("cover after null = %v", cleared.CoverMediaID)
	}

	t.Run("author cannot reassign", func(t *testing.T) {
		in := base
		in.AuthorID = &editor.ID
		if _, err := store.Update(ctx, e.ID, in, writer); !errors.Is(err, ErrForbidden) {
			t.Fatalf("error = %v, want ErrForbidden", err)
		}
		in.AuthorID = &writer.ID
		if _, err := store.Update(ctx, e.ID, in, writer); err != nil {
			t.Fatalf("naming the current author: %v", err)
		}
		if _, err := store.Create(ctx, Input{Type: "post", Slug: "cover-" + token(), Lang: "en", Title: "T", AuthorID: &editor.ID}, writer); !errors.Is(err, ErrForbidden) {
			t.Fatalf("create for another author error = %v, want ErrForbidden", err)
		}
	})

	t.Run("invalid input", func(t *testing.T) {
		pdf := newTestMedia(t, pool, "application/pdf", "live")
		pending := newTestMedia(t, pool, "image/png", "pending")
		missing := uuid.New()
		for _, id := range []uuid.UUID{pdf, pending, missing} {
			in := base
			in.CoverMediaID = OptionalID{Set: true, ID: &id}
			_, err := store.Update(ctx, e.ID, in, editor)
			wantField(t, err, "cover_media_id")
		}
		in := base
		in.AuthorID = &missing
		_, err := store.Update(ctx, e.ID, in, editor)
		wantField(t, err, "author_id")
		for _, bad := range []string{strings.Repeat("x", MaxExcerpt+1), "bad\x00text", "bad\xfftext"} {
			in = base
			in.Excerpt = &bad
			_, err = store.Update(ctx, e.ID, in, editor)
			wantField(t, err, "excerpt")
		}
	})

	t.Run("published entry", func(t *testing.T) {
		if _, err := store.SetStatus(ctx, e.ID, "published"); err != nil {
			t.Fatal(err)
		}
		live, err := store.Get(ctx, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		newExcerpt := "Draft summary"
		in := base
		in.CoverMediaID = OptionalID{Set: true, ID: &cover}
		in.Excerpt = &newExcerpt
		in.AuthorID = &editor.ID
		notify.Reset()
		saved, err := store.Save(ctx, e.ID, in, editor, SaveOptions{IfVersion: live.Version})
		if err != nil {
			t.Fatalf("save: %v", err)
		}
		if !saved.HasDraft || saved.Excerpt != newExcerpt || saved.Cover == nil || saved.Author == nil || saved.Author.ID != editor.ID {
			t.Fatalf("saved = %+v", saved)
		}
		row, err := store.Get(ctx, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.Excerpt != excerpt || row.CoverMediaID != nil {
			t.Fatalf("live row changed before publish: %q %v", row.Excerpt, row.CoverMediaID)
		}
		if !sameID(row.AuthorID, &editor.ID) {
			t.Fatalf("author = %v, want the new author at once", row.AuthorID)
		}
		if len(notify.Calls()) != 0 {
			t.Fatalf("draft save queued a deploy: %v", notify.Calls())
		}
		published, err := store.PublishDraft(ctx, e.ID, saved.Version, nil)
		if err != nil {
			t.Fatalf("publish draft: %v", err)
		}
		if published.Excerpt != newExcerpt || !sameID(published.CoverMediaID, &cover) {
			t.Fatalf("published = %q %v", published.Excerpt, published.CoverMediaID)
		}
		version := published.Version
		otherExcerpt := "Only the excerpt"
		for _, tc := range []struct {
			name string
			in   Input
		}{
			{"cover only", Input{Type: "post", Slug: e.Slug, Lang: "en", Title: "T2", CoverMediaID: OptionalID{Set: true}}},
			{"excerpt only", Input{Type: "post", Slug: e.Slug, Lang: "en", Title: "T2", Excerpt: &otherExcerpt}},
		} {
			saved, err := store.Save(ctx, e.ID, tc.in, editor, SaveOptions{IfVersion: version})
			if err != nil {
				t.Fatalf("%s: save: %v", tc.name, err)
			}
			notify.Reset()
			published, err := store.PublishDraft(ctx, e.ID, saved.Version, nil)
			if err != nil {
				t.Fatalf("%s: publish draft: %v", tc.name, err)
			}
			if !slices.Contains(notify.Tags(), "list:post:en") {
				t.Errorf("%s: publishing purged %v, want the post list too", tc.name, notify.Tags())
			}
			version = published.Version
		}
	})
}

package auth_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
)

func insertEntry(t *testing.T, ctx context.Context, pool *pgxpool.Pool, slug, status string, authorID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, author_id, status, title, publish_at)
		VALUES ($1, 'post', $2, 'en', $3, $4, $5, $2, now() + interval '1 day')`, id, slug, uuid.New(), authorID, status)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func entryStatus(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id uuid.UUID) string {
	t.Helper()
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM entries WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func TestRemovingPublishRightsUnschedulesEntries(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	if _, err := store.CreateUser(ctx, "admin@example.com", "Admin", auth.RoleAdministrator); err != nil {
		t.Fatal(err)
	}
	newAuthor := func(email string) auth.User {
		u, err := store.CreateUser(ctx, email, "Author", auth.RoleAuthor)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	demoted := newAuthor("demoted@example.com")
	demotedScheduled := insertEntry(t, ctx, pool, "demoted-scheduled", "scheduled", demoted.ID)
	demotedPublished := insertEntry(t, ctx, pool, "demoted-published", "published", demoted.ID)

	deleted := newAuthor("deleted@example.com")
	deletedScheduled := insertEntry(t, ctx, pool, "deleted-scheduled", "scheduled", deleted.ID)

	promoted := newAuthor("promoted@example.com")
	promotedScheduled := insertEntry(t, ctx, pool, "promoted-scheduled", "scheduled", promoted.ID)

	bystander := newAuthor("bystander@example.com")
	bystanderScheduled := insertEntry(t, ctx, pool, "bystander-scheduled", "scheduled", bystander.ID)

	if _, err := store.UpdateUserRole(ctx, demoted.ID, auth.RoleContributor); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteUser(ctx, deleted.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateUserRole(ctx, promoted.ID, auth.RoleEditor); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		id   uuid.UUID
		want string
	}{
		{"demoted author's scheduled entry", demotedScheduled, "draft"},
		{"demoted author's published entry", demotedPublished, "published"},
		{"deleted author's scheduled entry", deletedScheduled, "draft"},
		{"author moved to a publishing role", promotedScheduled, "scheduled"},
		{"another author's scheduled entry", bystanderScheduled, "scheduled"},
	} {
		if got := entryStatus(t, ctx, pool, tc.id); got != tc.want {
			t.Errorf("%s: status = %q, want %q", tc.name, got, tc.want)
		}
	}
}

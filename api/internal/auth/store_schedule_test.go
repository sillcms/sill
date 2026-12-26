package auth_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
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
	if _, err := store.DeleteUser(ctx, deleted.ID); err != nil {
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

// What stops when a user loses the right to publish: work they wrote, whoever
// scheduled it, and work they scheduled for others.
func TestLosingTheRightToPublishStopsWhatTheUserScheduled(t *testing.T) {
	remove := func(ctx context.Context, s *auth.Store, id uuid.UUID) error {
		_, err := s.DeleteUser(ctx, id)
		return err
	}
	deactivate := func(ctx context.Context, s *auth.Store, id uuid.UUID) error {
		_, err := s.DeactivateUser(ctx, id)
		return err
	}
	withdraw := func(ctx context.Context, s *auth.Store, id uuid.UUID) error {
		no := false
		_, err := s.UpdateUser(ctx, id, auth.UserChange{CanPublish: &no})
		return err
	}
	toAuthor := func(ctx context.Context, s *auth.Store, id uuid.UUID) error {
		_, err := s.UpdateUserRole(ctx, id, auth.RoleAuthor)
		return err
	}
	contributor := func(ctx context.Context, s *auth.Store, id uuid.UUID) error {
		_, err := s.UpdateUserRole(ctx, id, auth.RoleContributor)
		return err
	}
	const deactivated = `UPDATE users SET deactivated_at = now() WHERE id = $1`
	for _, tc := range []struct {
		name string
		role string
		// first changes the row directly, as something that happened before the
		// work was scheduled.
		first  string
		change func(context.Context, *auth.Store, uuid.UUID) error
		// What stops: own work the user scheduled, own work an editor scheduled,
		// and work the user scheduled for someone else.
		own, byOther, forOther bool
	}{
		{"editor deleted", "editor", "", remove, true, true, true},
		{"editor deactivated", "editor", "", deactivate, true, true, true},
		{"editor's publishing withdrawn", "editor", "", withdraw, true, true, true},
		{"editor to author", "editor", "", toAuthor, false, false, true},
		{"author to contributor", "author", "", contributor, true, true, false},
		{"author's role saved unchanged", "author", "", toAuthor, false, false, false},
		// They could never publish, so an editor's schedule of their entry does
		// not rest on them. What they are on record for scheduling themselves
		// has lost its user.
		{"contributor's role saved unchanged", "contributor", "", contributor, false, false, false},
		{"contributor's publishing withdrawn", "contributor", "", withdraw, false, false, false},
		{"contributor deactivated", "contributor", "", deactivate, true, false, true},
		{"contributor deleted", "contributor", "", remove, true, false, true},
		{"withdrawn author deactivated", "author", `UPDATE users SET can_publish = false WHERE id = $1`, deactivate, true, false, true},
		{"deactivated author deactivated again", "author", deactivated, deactivate, true, false, true},
		{"deactivated author to contributor", "author", deactivated, contributor, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, pool := testPool(t)
			store := auth.NewStore(pool)
			user, other := testdb.User(t, pool, tc.role), testdb.User(t, pool, "editor")
			testdb.User(t, pool, "administrator")

			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			entry := func(slug string, author, by uuid.UUID) uuid.UUID {
				id := insertEntry(t, ctx, pool, slug, "scheduled", author)
				exec(`UPDATE entries SET scheduled_by = $2 WHERE id = $1`, id, by)
				return id
			}
			draft := func(slug string, author, by uuid.UUID) uuid.UUID {
				id := insertEntry(t, ctx, pool, slug, "published", author)
				exec(`INSERT INTO entry_drafts (entry_id, type, slug, lang, title, body, seo, excerpt, publish_at, scheduled_version, scheduled_by)
					VALUES ($1, 'post', $2, 'en', 'Draft', '[]', '{}', '', now() + interval '1 day', 1, $3)`, id, slug, by)
				return id
			}
			release := func(name string, author, by uuid.UUID) (uuid.UUID, uuid.UUID) {
				id, member := uuid.New(), insertEntry(t, ctx, pool, name, "draft", author)
				exec(`INSERT INTO releases (id, name, status, publish_at, scheduled_by) VALUES ($1, $2, 'scheduled', now() + interval '1 day', $3)`, id, name, by)
				exec(`INSERT INTO release_entries (release_id, entry_id, kind, pinned_version, pinned_terms_version, type, lang, title, slug, body, seo, release_status)
					VALUES ($1, $2, 'new', 1, 1, 'post', 'en', 'Pinned', 'pinned', '[]', '{}', 'scheduled')`, id, member)
				return id, member
			}
			stopped := func(kind string, id uuid.UUID) bool {
				t.Helper()
				var stop bool
				if err := pool.QueryRow(ctx, map[string]string{
					"entry": `SELECT status = 'draft' AND version = 2 FROM entries WHERE id = $1`,
					"draft": `SELECT needs_review AND needs_review_reason <> '' FROM entry_drafts WHERE entry_id = $1`,
					"release": `SELECT r.status = 'failed' AND r.failure_reason <> '' AND m.release_status = 'failed' AND m.failure_reason <> ''
						FROM releases r JOIN release_entries m ON m.release_id = r.id WHERE r.id = $1`,
				}[kind], id).Scan(&stop); err != nil {
					t.Fatal(err)
				}
				return stop
			}
			type row struct {
				name string
				kind string
				id   uuid.UUID
				want bool
			}
			if tc.first != "" {
				exec(tc.first, user)
			}
			ownRelease, _ := release("own-release", user, user)
			forOther, _ := release("release-for-other", other, user)
			byOther, _ := release("release-by-other", user, other)
			neither, _ := release("release-neither", other, other)
			rows := []row{
				{"own entry", "entry", entry("own", user, user), tc.own},
				{"entry scheduled for another", "entry", entry("for-other", other, user), tc.forOther},
				{"own entry scheduled by another", "entry", entry("by-other", user, other), tc.byOther},
				{"another's entry", "entry", entry("neither", other, other), false},
				{"own change", "draft", draft("own-draft", user, user), tc.own},
				{"change scheduled for another", "draft", draft("draft-for-other", other, user), tc.forOther},
				{"own change scheduled by another", "draft", draft("draft-by-other", user, other), tc.byOther},
				{"another's change", "draft", draft("draft-neither", other, other), false},
				{"own release", "release", ownRelease, tc.own},
				{"release scheduled for another", "release", forOther, tc.forOther},
				{"release of another holding own entry", "release", byOther, tc.byOther},
				{"another's release", "release", neither, false},
			}
			if err := tc.change(ctx, store, user); err != nil {
				t.Fatal(err)
			}
			for _, r := range rows {
				if got := stopped(r.kind, r.id); got != r.want {
					t.Errorf("%s: stopped = %v, want %v", r.name, got, r.want)
				}
			}
		})
	}
}

const (
	lockEntry   = `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`
	lockRelease = `SELECT 1 FROM releases WHERE id = $1 FOR UPDATE`
	lockUser    = `SELECT 1 FROM users WHERE id = $1 FOR SHARE`
)

// A write to an entry locks the entry and then the users it names, such as a
// new author.
func TestUserChangesLockScheduledWorkBeforeTheUser(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   func(context.Context, *auth.Store, uuid.UUID) error
	}{
		{"role change", func(ctx context.Context, s *auth.Store, id uuid.UUID) error {
			_, err := s.UpdateUserRole(ctx, id, auth.RoleContributor)
			return err
		}},
		{"deactivation", func(ctx context.Context, s *auth.Store, id uuid.UUID) error {
			_, err := s.DeactivateUser(ctx, id)
			return err
		}},
		{"an administrator's deactivation", func(ctx context.Context, s *auth.Store, id uuid.UUID) error {
			if _, err := s.UpdateUserRole(ctx, id, auth.RoleAdministrator); err != nil {
				return err
			}
			_, err := s.DeactivateUser(ctx, id)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, pool := testPool(t)
			store := auth.NewStore(pool)
			testdb.User(t, pool, "administrator")
			user := testdb.User(t, pool, "editor")
			entry := insertEntry(t, ctx, pool, "scheduled", "scheduled", user)
			testdb.LocksInOrder(t, pool, func() error { return tc.op(ctx, store, user) }, lockEntry, entry, lockUser, user)
		})
	}
}

func TestUserDeactivationLocksAScheduledReleaseBeforeItsEntries(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	testdb.User(t, pool, "administrator")
	user := testdb.User(t, pool, "editor")
	entry, release := insertEntry(t, ctx, pool, "scheduled", "scheduled", user), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO releases (id, name, status, publish_at, scheduled_by)
		VALUES ($1, 'Release', 'scheduled', now() + interval '1 day', $2)`, release, user); err != nil {
		t.Fatal(err)
	}
	testdb.LocksInOrder(t, pool, func() error {
		_, err := store.DeactivateUser(ctx, user)
		return err
	}, lockRelease, release, lockEntry, entry)
}

// Every change that takes an administrator away locks all administrators by id.
func TestDemotionLocksAdministratorsByID(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	a, b := testdb.User(t, pool, "administrator"), testdb.User(t, pool, "administrator")
	if a.String() > b.String() {
		a, b = b, a
	}
	testdb.LocksInOrder(t, pool, func() error {
		_, err := store.UpdateUserRole(ctx, b, auth.RoleEditor)
		return err
	}, lockUser, a, lockUser, b)
}

// Changes that take a user's access away lock the user together with the
// administrators, by id, so one who has just become an administrator does not
// turn the order around.
func TestLeavingLocksTheUserAndAdministratorsByID(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	for name, op := range map[string]func(uuid.UUID) error{
		"demote":     func(id uuid.UUID) error { _, err := store.UpdateUserRole(ctx, id, auth.RoleAuthor); return err },
		"deactivate": func(id uuid.UUID) error { _, err := store.DeactivateUser(ctx, id); return err },
		"delete":     func(id uuid.UUID) error { _, err := store.DeleteUser(ctx, id); return err },
	} {
		t.Run(name, func(t *testing.T) {
			testdb.Reset(t, pool)
			user, admin := testdb.User(t, pool, "editor"), testdb.User(t, pool, "administrator")
			for user.String() > admin.String() {
				user = testdb.User(t, pool, "editor")
			}
			testdb.LocksInOrder(t, pool, func() error { return op(user) }, lockUser, user, lockUser, admin)
		})
	}
}

// Deleting a user clears their name on entries they only edited, so those are
// locked with the scheduled ones, by id.
func TestUserDeletionLocksEveryEntryThatNamesThem(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	testdb.User(t, pool, "administrator")
	user, other := testdb.User(t, pool, "editor"), testdb.User(t, pool, "editor")
	edited, scheduled := insertEntry(t, ctx, pool, "first", "draft", other), insertEntry(t, ctx, pool, "second", "draft", other)
	if edited.String() > scheduled.String() {
		edited, scheduled = scheduled, edited
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET updated_by = $1, status = CASE WHEN id = $2 THEN 'scheduled' ELSE status END,
		scheduled_by = CASE WHEN id = $2 THEN $1::uuid END WHERE id IN ($2, $3)`, user, scheduled, edited); err != nil {
		t.Fatal(err)
	}
	testdb.LocksInOrder(t, pool, func() error { _, err := store.DeleteUser(ctx, user); return err }, lockEntry, edited, lockEntry, scheduled)
}

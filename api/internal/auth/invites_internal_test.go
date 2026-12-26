package auth

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/testdb"
)

func copiedInvite(t *testing.T, store *Store, inviter uuid.UUID, email string) string {
	t.Helper()
	off := false
	_, link, err := store.CreateInvite(t.Context(), inviter, InviteInput{Email: email, Role: "editor", SendEmail: &off})
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}
	return link[len(link)-64:]
}

func TestInviteTokenIsComparedInConstantTime(t *testing.T) {
	store := NewStore(testdb.Open(t))
	admin, err := store.CreateUser(t.Context(), "ct-admin@example.test", "CT Admin", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	token := copiedInvite(t, store, admin.ID, "ct@example.test")

	original := constantTimeCompare
	defer func() { constantTimeCompare = original }()
	constantTimeCompare = func([]byte, []byte) int { return 0 }
	if _, err := store.LookupInvite(t.Context(), token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lookup when the constant-time compare fails = %v, want ErrNotFound", err)
	}
	in := AcceptInput{Token: token, Name: "CT Person", Password: "a strong passphrase 42"}
	calls := 0
	constantTimeCompare = func(a, b []byte) int {
		calls++
		if calls == 2 {
			return 0
		}
		return original(a, b)
	}
	if _, err := store.AcceptInvite(t.Context(), in); !errors.Is(err, ErrNotFound) || calls != 2 {
		t.Fatalf("accept when the in-transaction compare fails = %v after %d compares, want ErrNotFound after 2", err, calls)
	}

	constantTimeCompare = original
	if _, err := store.AcceptInvite(t.Context(), in); err != nil {
		t.Fatalf("accept = %v", err)
	}
}

func TestDeactivatingAUserRevokesTheirPendingInvites(t *testing.T) {
	store := NewStore(testdb.Open(t))
	ctx := t.Context()
	if _, err := store.CreateUser(ctx, "keeper@example.test", "Keeper", RoleAdministrator); err != nil {
		t.Fatal(err)
	}
	leaver, err := store.CreateUser(ctx, "leaver@example.test", "Leaver", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	token := copiedInvite(t, store, leaver.ID, "invited-by-leaver@example.test")
	if _, err := store.DeactivateUser(ctx, leaver.ID); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	var gone InviteGoneError
	if _, err := store.LookupInvite(ctx, token); !errors.As(err, &gone) || gone.State != "revoked" {
		t.Fatalf("lookup after the inviter was deactivated = %v, want revoked", err)
	}
	if _, err := store.AcceptInvite(ctx, AcceptInput{Token: token, Name: "Late", Password: "a strong passphrase 42"}); !errors.As(err, &gone) {
		t.Fatalf("accept after the inviter was deactivated = %v, want gone", err)
	}
}

func TestDeletingAUserRevokesTheirPendingInvites(t *testing.T) {
	store := NewStore(testdb.Open(t))
	ctx := t.Context()
	if _, err := store.CreateUser(ctx, "del-keeper@example.test", "Keeper", RoleAdministrator); err != nil {
		t.Fatal(err)
	}
	leaver, err := store.CreateUser(ctx, "del-leaver@example.test", "Leaver", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	token := copiedInvite(t, store, leaver.ID, "invited-by-deleted@example.test")
	if _, err := store.DeleteUser(ctx, leaver.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	var gone InviteGoneError
	if _, err := store.LookupInvite(ctx, token); !errors.As(err, &gone) || gone.State != "revoked" {
		t.Fatalf("lookup after the inviter was deleted = %v, want revoked", err)
	}
	if _, err := store.AcceptInvite(ctx, AcceptInput{Token: token, Name: "Late", Password: "a strong passphrase 42"}); !errors.As(err, &gone) {
		t.Fatalf("accept after the inviter was deleted = %v, want gone", err)
	}
}

func TestADeactivatedInviterCannotCreateAnInvite(t *testing.T) {
	store := NewStore(testdb.Open(t))
	ctx := t.Context()
	if _, err := store.CreateUser(ctx, "gate-keeper@example.test", "Keeper", RoleAdministrator); err != nil {
		t.Fatal(err)
	}
	leaver, err := store.CreateUser(ctx, "gate-leaver@example.test", "Leaver", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeactivateUser(ctx, leaver.ID); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	off := false
	in := InviteInput{Email: "after-deactivation@example.test", Role: "editor", SendEmail: &off}
	if _, _, err := store.CreateInvite(ctx, leaver.ID, in); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("create by a deactivated inviter = %v, want ErrInvalidToken", err)
	}
	if _, _, err := store.CreateInvite(ctx, uuid.New(), in); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("create by a deleted inviter = %v, want ErrInvalidToken", err)
	}
	var n int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM user_invites WHERE email = $1`, in.Email).Scan(&n); err != nil || n != 0 {
		t.Fatalf("invites stored = %d (%v), want 0", n, err)
	}
}

func TestDemotingAnAdministratorRevokesTheirPendingInvites(t *testing.T) {
	store := NewStore(testdb.Open(t))
	ctx := t.Context()
	if _, err := store.CreateUser(ctx, "demote-keeper@example.test", "Keeper", RoleAdministrator); err != nil {
		t.Fatal(err)
	}
	sender, err := store.CreateUser(ctx, "demote-sender@example.test", "Sender", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	token := copiedInvite(t, store, sender.ID, "invited-by-demoted@example.test")
	if _, err := store.UpdateUserRole(ctx, sender.ID, RoleEditor); err != nil {
		t.Fatalf("demote: %v", err)
	}
	var gone InviteGoneError
	if _, err := store.LookupInvite(ctx, token); !errors.As(err, &gone) || gone.State != "revoked" {
		t.Fatalf("lookup after the inviter was demoted = %v, want revoked", err)
	}
	if _, err := store.AcceptInvite(ctx, AcceptInput{Token: token, Name: "Late", Password: "a strong passphrase 42"}); !errors.As(err, &gone) {
		t.Fatalf("accept after the inviter was demoted = %v, want gone", err)
	}
}

func TestChangingBetweenNonAdministratorRolesLeavesInvitesAlone(t *testing.T) {
	store := NewStore(testdb.Open(t))
	ctx := t.Context()
	if _, err := store.CreateUser(ctx, "keep-keeper@example.test", "Keeper", RoleAdministrator); err != nil {
		t.Fatal(err)
	}
	sender, err := store.CreateUser(ctx, "keep-sender@example.test", "Sender", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	token := copiedInvite(t, store, sender.ID, "invited-by-editor@example.test")
	// A non-administrator has no invites in normal use; the role is changed
	// underneath to leave one behind.
	if _, err := store.pool.Exec(ctx, `UPDATE users SET role = 'editor' WHERE id = $1`, sender.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateUserRole(ctx, sender.ID, RoleAuthor); err != nil {
		t.Fatalf("change role: %v", err)
	}
	if _, err := store.LookupInvite(ctx, token); err != nil {
		t.Fatalf("lookup after an editor became an author = %v, want the invite still pending", err)
	}
}

func TestADemotedInviterCannotCreateAnInvite(t *testing.T) {
	store := NewStore(testdb.Open(t))
	ctx := t.Context()
	sender, err := store.CreateUser(ctx, "demoted-sender@example.test", "Sender", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	// The route guard saw an administrator; another administrator demotes the
	// sender before the invite transaction runs.
	if _, err := store.pool.Exec(ctx, `UPDATE users SET role = 'editor' WHERE id = $1`, sender.ID); err != nil {
		t.Fatal(err)
	}
	off := false
	in := InviteInput{Email: "after-demotion@example.test", Role: "editor", SendEmail: &off}
	if _, _, err := store.CreateInvite(ctx, sender.ID, in); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("create by a demoted inviter = %v, want ErrInvalidToken", err)
	}
	var n int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM user_invites WHERE email = $1`, in.Email).Scan(&n); err != nil || n != 0 {
		t.Fatalf("invites stored = %d (%v), want 0", n, err)
	}
}

// discardJobs accepts every job, for tests that never read the mail.
type discardJobs struct{}

func (discardJobs) InsertTx(context.Context, pgx.Tx, river.JobArgs, *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return nil, nil
}

// The administrator who renews an invite holds its new link, so the invite
// must end with their account or role and no longer with the first inviter's.
func TestRenewingAnInviteMakesTheRenewerItsInviter(t *testing.T) {
	store := NewStore(testdb.Open(t))
	store.SetEmailJobs(discardJobs{})
	ctx := t.Context()
	admin := func(name string) uuid.UUID {
		t.Helper()
		u, err := store.CreateUser(ctx, uuid.NewString()+"@example.test", name, RoleAdministrator)
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	admin("Keeper")
	deactivate := func(id uuid.UUID) error { _, err := store.DeactivateUser(ctx, id); return err }
	demote := func(id uuid.UUID) error { _, err := store.UpdateUserRole(ctx, id, RoleEditor); return err }
	remove := func(id uuid.UUID) error { _, err := store.DeleteUser(ctx, id); return err }
	renewals := map[string]func(renewer, id uuid.UUID) (Invite, error){
		"link": func(renewer, id uuid.UUID) (Invite, error) {
			inv, _, err := store.NewInviteLink(ctx, renewer, id, nil)
			return inv, err
		},
		"resend": func(renewer, id uuid.UUID) (Invite, error) { return store.ResendInvite(ctx, renewer, id, nil) },
	}
	endings := map[string]func(uuid.UUID) error{"deactivated": deactivate, "demoted": demote, "deleted": remove}
	type row struct {
		revoked bool
		hash    []byte
		gen     int64
	}
	read := func(t *testing.T, id uuid.UUID) row {
		t.Helper()
		var r row
		if err := store.pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL, token_hash, email_generation FROM user_invites WHERE id = $1`, id).
			Scan(&r.revoked, &r.hash, &r.gen); err != nil {
			t.Fatal(err)
		}
		return r
	}
	invite := func(t *testing.T, inviter uuid.UUID) uuid.UUID {
		t.Helper()
		off := false
		inv, _, err := store.CreateInvite(ctx, inviter, InviteInput{Email: uuid.NewString() + "@example.test", Role: "administrator", SendEmail: &off})
		if err != nil {
			t.Fatal(err)
		}
		return inv.ID
	}
	for how, renew := range renewals {
		for what, end := range endings {
			t.Run(how+" then renewer "+what, func(t *testing.T) {
				first, renewer := admin("First"), admin("Renewer")
				id := invite(t, first)
				inv, err := renew(renewer, id)
				if err != nil {
					t.Fatal(err)
				}
				if inv.InvitedBy == nil || *inv.InvitedBy != renewer || inv.InvitedByName != "Renewer" {
					t.Errorf("inviter after the renewal = %v %q, want the renewer", inv.InvitedBy, inv.InvitedByName)
				}
				if err := end(first); err != nil {
					t.Fatal(err)
				}
				if read(t, id).revoked {
					t.Error("the renewed invite ended with the first inviter")
				}
				if err := end(renewer); err != nil {
					t.Fatal(err)
				}
				if !read(t, id).revoked {
					t.Error("the renewed invite is still open after its renewer was " + what)
				}
			})
			if what == "deleted" {
				continue
			}
			t.Run(how+" by a "+what+" administrator", func(t *testing.T) {
				renewer := admin("Former")
				id := invite(t, admin("First"))
				if err := end(renewer); err != nil {
					t.Fatal(err)
				}
				before := read(t, id)
				if _, err := renew(renewer, id); !errors.Is(err, ErrInvalidToken) {
					t.Errorf("renewal = %v, want ErrInvalidToken", err)
				}
				if after := read(t, id); after.gen != before.gen || !bytes.Equal(after.hash, before.hash) {
					t.Error("the refused renewal replaced the link")
				}
			})
		}
	}
}

func TestConcurrentAcceptsCreateOneUser(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	admin, err := store.CreateUser(t.Context(), "race-admin@example.test", "Race Admin", RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	token := copiedInvite(t, store, admin.ID, "race@example.test")

	const n = 4
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			_, errs[i] = store.AcceptInvite(t.Context(), AcceptInput{Token: token, Name: "Racer", Password: "a strong passphrase 42"})
		})
	}
	close(start)
	wg.Wait()

	ok := 0
	for _, err := range errs {
		var gone InviteGoneError
		switch {
		case err == nil:
			ok++
		case errors.As(err, &gone) && gone.State == "used":
		default:
			t.Errorf("concurrent accept = %v, want success or used", err)
		}
	}
	if ok != 1 {
		t.Fatalf("successful accepts = %d, want 1", ok)
	}
	var users int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email = 'race@example.test'`).Scan(&users); err != nil || users != 1 {
		t.Fatalf("users created = %d (%v), want 1", users, err)
	}
}

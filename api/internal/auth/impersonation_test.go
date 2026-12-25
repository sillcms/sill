package auth_test

import (
	"context"
	"errors"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func signedInUser(t *testing.T, ctx context.Context, store *auth.Store, email string, role auth.Role) (auth.User, *auth.Session, string) {
	t.Helper()
	u, err := store.CreateUser(ctx, email, "Name of "+string(role), role)
	if err != nil {
		t.Fatalf("create %s: %v", role, err)
	}
	reset, _, err := store.CreateResetToken(ctx, email)
	if err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if err := store.ResetPassword(ctx, reset, testPassword); err != nil {
		t.Fatalf("set password: %v", err)
	}
	token, _, err := login(store, ctx, email, testPassword)
	if err != nil {
		t.Fatalf("login %s: %v", email, err)
	}
	_, sess, err := store.ResolveSession(ctx, token)
	if err != nil {
		t.Fatalf("resolve %s: %v", email, err)
	}
	return u, sess, token
}

func TestImpersonationSwitchesAndReturns(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	admin, sess, token := signedInUser(t, ctx, store, "admin@example.test", auth.RoleAdministrator)
	other, _, _ := signedInUser(t, ctx, store, "other-admin@example.test", auth.RoleAdministrator)
	editor, err := store.CreateUser(ctx, "editor@example.test", "Edna", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}

	refused := []struct {
		name   string
		target auth.User
		reason string
	}{
		{"empty reason", editor, "   "},
		{"yourself", admin, "check"},
		{"another administrator", other, "check"},
	}
	for _, tc := range refused {
		var verr auth.ValidationError
		if _, err := store.StartImpersonation(ctx, &admin, sess.ID, tc.target.ID, tc.reason); !errors.As(err, &verr) {
			t.Errorf("%s: err = %v, want a validation error", tc.name, err)
		}
	}

	imp, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "reproduce a bug")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if imp.AdministratorName != "Name of administrator" || imp.TargetName != "Edna" || imp.Reason != "reproduce a bug" || !imp.Active {
		t.Fatalf("impersonation = %+v", imp)
	}
	if _, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "again"); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("nested start err = %v, want a conflict", err)
	}

	u, resolved, err := store.ResolveSession(ctx, token)
	if err != nil {
		t.Fatalf("resolve while impersonating: %v", err)
	}
	if u.ID != editor.ID || u.Role != auth.RoleEditor || u.Has(auth.CapUsersManage) {
		t.Fatalf("acting user = %+v, want the editor with editor capabilities", u)
	}
	if resolved.Impersonation == nil || resolved.Impersonation.ID != imp.ID || resolved.UserID != admin.ID {
		t.Fatalf("session = %+v, want the administrator's session carrying the impersonation", resolved)
	}
	if active, err := store.ActiveSessionUser(ctx, sess.ID); err != nil || active.ID != editor.ID {
		t.Fatalf("ActiveSessionUser = %v, %v, want the editor", active, err)
	}

	history, err := store.ListLoginHistory(ctx, editor.ID, auth.LoginHistoryFilter{}, 50, 0)
	if err != nil || len(history) != 0 {
		t.Fatalf("editor login history = %v, %v, want none", history, err)
	}
	sessions, err := store.ListSessions(ctx, editor.ID, sess.ID, 50, 0)
	if err != nil || len(sessions) != 0 {
		t.Fatalf("editor sessions = %v, %v, want none", sessions, err)
	}

	ended, err := store.EndImpersonation(ctx, sess.ID, auth.ImpersonationEndExit)
	if err != nil || ended.Active || ended.EndCause != auth.ImpersonationEndExit {
		t.Fatalf("end = %+v, %v", ended, err)
	}
	if u, _, err := store.ResolveSession(ctx, token); err != nil || u.ID != admin.ID {
		t.Fatalf("resolve after exit = %v, %v, want the administrator", u, err)
	}
	if _, err := store.EndImpersonation(ctx, sess.ID, auth.ImpersonationEndExit); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("second end err = %v, want ErrNotFound", err)
	}
}

func TestImpersonationEnds(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	admin, sess, token := signedInUser(t, ctx, store, "admin@example.test", auth.RoleAdministrator)
	editor, err := store.CreateUser(ctx, "editor@example.test", "Edna", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	start := func() auth.Impersonation {
		t.Helper()
		imp, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "check")
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		return imp
	}
	causeOf := func(id any) string {
		t.Helper()
		list, err := store.ListImpersonations(ctx, 50, 0)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		for _, imp := range list {
			if imp.ID == id {
				if imp.Active || imp.EndedAt == nil {
					t.Fatalf("impersonation %v still active", id)
				}
				return imp.EndCause
			}
		}
		t.Fatalf("impersonation %v not listed", id)
		return ""
	}

	timedOut := start()
	if _, err := pool.Exec(ctx, `UPDATE impersonations SET started_at = now() - interval '31 minutes' WHERE id = $1`, timedOut.ID); err != nil {
		t.Fatal(err)
	}
	if u, _, err := store.ResolveSession(ctx, token); err != nil || u.ID != admin.ID {
		t.Fatalf("resolve after the limit = %v, %v, want the administrator", u, err)
	}
	if got := causeOf(timedOut.ID); got != auth.ImpersonationEndTimeout {
		t.Errorf("cause = %q, want timeout", got)
	}

	disabled := start()
	if _, err := store.DeactivateUser(ctx, editor.ID); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	if u, _, err := store.ResolveSession(ctx, token); err != nil || u.ID != admin.ID {
		t.Fatalf("resolve after deactivation = %v, %v, want the administrator", u, err)
	}
	if got := causeOf(disabled.ID); got != auth.ImpersonationEndTargetDisabled {
		t.Errorf("cause = %q, want target_disabled", got)
	}
	if _, err := store.ReactivateUser(ctx, editor.ID); err != nil {
		t.Fatalf("reactivate: %v", err)
	}

	signedOut := start()
	if err := store.DeleteSession(ctx, sess.ID); err != nil {
		t.Fatalf("sign out: %v", err)
	}
	if got := causeOf(signedOut.ID); got != auth.ImpersonationEndSignOut {
		t.Errorf("cause = %q, want sign_out", got)
	}
}

func TestStartImpersonationRechecksTheSession(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	n := 0
	setup := func(t *testing.T) (auth.User, *auth.Session, auth.User) {
		t.Helper()
		n++
		admin, sess, _ := signedInUser(t, ctx, store, "recheck-admin-"+string(rune('a'+n))+"@example.test", auth.RoleAdministrator)
		editor, err := store.CreateUser(ctx, "recheck-editor-"+string(rune('a'+n))+"@example.test", "Edna", auth.RoleEditor)
		if err != nil {
			t.Fatalf("create editor: %v", err)
		}
		return admin, sess, editor
	}

	t.Run("expired session", func(t *testing.T) {
		admin, sess, editor := setup(t)
		if _, err := pool.Exec(ctx, `UPDATE admin_sessions SET expires_at = now() - interval '1 minute' WHERE id = $1`, sess.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "check"); !errors.Is(err, auth.ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("second factor pending", func(t *testing.T) {
		admin, sess, editor := setup(t)
		if _, err := pool.Exec(ctx, `UPDATE admin_sessions SET second_factor_state = 'pending_verification' WHERE id = $1`, sess.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "check"); !errors.Is(err, auth.ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("administrator deactivated", func(t *testing.T) {
		admin, sess, editor := setup(t)
		if _, err := pool.Exec(ctx, `UPDATE users SET deactivated_at = now() WHERE id = $1`, admin.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "check"); !errors.Is(err, auth.ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("administrator demoted", func(t *testing.T) {
		admin, sess, editor := setup(t)
		if _, err := pool.Exec(ctx, `UPDATE users SET role = 'editor' WHERE id = $1`, admin.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "check"); !errors.Is(err, auth.ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("administrator demotion commits during start", func(t *testing.T) {
		admin, sess, editor := setup(t)
		if _, err := store.CreateUser(ctx, "recheck-other-admin-"+string(rune('a'+n))+"@example.test", "Other", auth.RoleAdministrator); err != nil {
			t.Fatalf("create another administrator: %v", err)
		}
		err := testdb.ChangeDuring(t, pool, func() error {
			_, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "check")
			return err
		}, `UPDATE users SET role = 'editor' WHERE id = $1`, admin.ID)
		if !errors.Is(err, auth.ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})
}

func TestStartImpersonationLocksTheAdministratorBeforeTheSession(t *testing.T) {
	ctx, pool := testPool(t)
	store := auth.NewStore(pool)
	admin, sess, _ := signedInUser(t, ctx, store, "lock-admin@example.test", auth.RoleAdministrator)
	editor, err := store.CreateUser(ctx, "lock-editor@example.test", "Edna", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	testdb.LocksInOrder(t, pool, func() error {
		_, err := store.StartImpersonation(ctx, &admin, sess.ID, editor.ID, "check")
		return err
	}, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, admin.ID, `SELECT 1 FROM admin_sessions WHERE id = $1 FOR UPDATE`, sess.ID)
}

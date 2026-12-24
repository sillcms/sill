package backups

import (
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

// site runs statements against a test's database.
type site struct {
	*testing.T
	pool *pgxpool.Pool
}

func (s site) exec(sql string, args ...any) {
	s.Helper()
	if _, err := s.pool.Exec(s.Context(), sql, args...); err != nil {
		s.Fatal(err)
	}
}

func (s site) user(role string) uuid.UUID {
	s.Helper()
	id := testdb.User(s.T, s.pool, role)
	s.exec(`UPDATE users SET password_hash = 'old' WHERE id = $1`, id)
	return id
}

func (s site) account(id uuid.UUID) string {
	s.Helper()
	rows, err := s.pool.Query(s.Context(), `SELECT role || CASE WHEN can_publish THEN '' ELSE ', cannot publish' END
		|| CASE WHEN deactivated_at IS NULL THEN '' ELSE ', disabled' END FROM users WHERE id = $1`, id)
	if err != nil {
		s.Fatal(err)
	}
	defer rows.Close()
	account := "none"
	for rows.Next() {
		if err := rows.Scan(&account); err != nil {
			s.Fatal(err)
		}
	}
	return account
}

func (s site) addPasskey(user uuid.UUID) uuid.UUID {
	s.Helper()
	id := uuid.New()
	s.exec(`INSERT INTO passkey_handles (user_id, rp_id, handle) VALUES ($1, 'site', uuid_send($1)) ON CONFLICT DO NOTHING`, user)
	s.exec(`INSERT INTO passkey_credentials (id, user_id, rp_id, credential_id, public_key) VALUES ($1, $2, 'site', uuid_send($1), 'key')`, id, user)
	return id
}

func (s site) addIdentity(user uuid.UUID) uuid.UUID {
	s.Helper()
	id := uuid.New()
	s.exec(`INSERT INTO user_identities (id, user_id, issuer, subject, email) VALUES ($1, $2, 'https://sso.example', $1::uuid::text, 'a@example.com')`, id, user)
	s.exec(`UPDATE users SET email_managed_by = 'SSO' WHERE id = $1`, user)
	return id
}

func (s site) setTwoStep(user uuid.UUID, secret string, recoveryCodes ...string) {
	s.Helper()
	s.exec(`INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled) VALUES ($1, $2, to_jsonb(coalesce($3::text[], '{}')), true)
		ON CONFLICT (user_id) DO UPDATE SET secret_ciphertext = excluded.secret_ciphertext, recovery_code_hashes = excluded.recovery_code_hashes`,
		user, secret, recoveryCodes)
}

func (s site) texts(sql string, args ...any) []string {
	s.Helper()
	var list []string
	if err := s.pool.QueryRow(s.Context(), `SELECT coalesce(array_agg(v ORDER BY v), '{}') FROM (`+sql+`) t(v)`, args...).Scan(&list); err != nil {
		s.Fatal(err)
	}
	return list
}

func sorted(ids ...uuid.UUID) []string {
	list := []string{}
	for _, id := range ids {
		list = append(list, id.String())
	}
	slices.Sort(list)
	return list
}

// restoreAs restores the backup in a run that user started.
func restoreAs(t *testing.T, s *Store, pool *pgxpool.Pool, user, backupID uuid.UUID) {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, backup_id, created_by) VALUES ($1, 'restore', $2, $3)`, id, backupID, user); err != nil {
		t.Fatal(err)
	}
	if err := workRun(t.Context(), s, id); err != nil {
		t.Fatalf("restore: %v", err)
	}
}

func TestRestoreGivesNobodyMoreAccessThanJustBefore(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db, users, logs := site{t, pool}, auth.NewStore(pool), captureLogs(t)
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	setRole := func(id uuid.UUID, role auth.Role) {
		t.Helper()
		must(users.UpdateUser(t.Context(), id, auth.UserChange{Role: &role}))
	}

	admin, untouched, demoted, promoted := db.user("administrator"), db.user("author"), db.user("administrator"), db.user("author")
	withdrawn, disabled, deleted, reactivated := db.user("editor"), db.user("editor"), db.user("editor"), db.user("editor")
	must(users.DeactivateUser(t.Context(), reactivated))
	token, _, err := users.CreateToken(t.Context(), demoted, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	keptPasskey, removedPasskey := db.addPasskey(admin), db.addPasskey(admin)
	keptIdentity, removedIdentity := db.addIdentity(admin), db.addIdentity(untouched)
	db.setTwoStep(admin, "same", "code 1", "code 2")
	db.setTwoStep(untouched, "removed")
	db.setTwoStep(demoted, "replaced")
	backupID := backUp(t, s, pool)

	setRole(demoted, auth.RoleEditor)
	setRole(promoted, auth.RoleAdministrator)
	no := false
	must(users.UpdateUser(t.Context(), withdrawn, auth.UserChange{CanPublish: &no}))
	must(users.DeactivateUser(t.Context(), disabled))
	must(nil, users.DeleteUser(t.Context(), deleted))
	must(users.ReactivateUser(t.Context(), reactivated))
	db.exec(`DELETE FROM passkey_credentials WHERE id = $1`, removedPasskey)
	db.addPasskey(admin) // not in the backup
	db.exec(`DELETE FROM user_identities WHERE id = $1`, removedIdentity)
	db.setTwoStep(admin, "same", "code 2") // code 1 is used
	db.exec(`DELETE FROM user_totp WHERE user_id = $1`, untouched)
	db.setTwoStep(demoted, "current")
	restoreAs(t, s, pool, admin, backupID)

	for _, tc := range []struct {
		name string
		id   uuid.UUID
		want string
	}{
		{"untouched", untouched, "author"},
		{"demoted", demoted, "editor"},
		{"promoted since the backup", promoted, "author"},
		{"publishing withdrawn", withdrawn, "editor, cannot publish"},
		{"disabled", disabled, "editor, disabled"},
		{"deleted", deleted, "editor, disabled"},
		{"reactivated since the backup", reactivated, "editor, disabled"},
		{"administrator", admin, "administrator"},
	} {
		if got := db.account(tc.id); got != tc.want {
			t.Errorf("account %s = %q after the restore, want %q", tc.name, got, tc.want)
		}
	}
	if u, _, err := users.ResolveToken(t.Context(), token); err != nil || u.Role != auth.RoleEditor {
		t.Errorf("the demoted account's API token = %+v, err %v; want it to work as editor", u, err)
	}
	if got, want := db.texts(`SELECT id::text FROM passkey_credentials`), sorted(keptPasskey); !slices.Equal(got, want) {
		t.Errorf("passkeys = %v, want only the one that was there all along, %v", got, want)
	}
	if got, want := db.texts(`SELECT id::text FROM user_identities`), sorted(keptIdentity); !slices.Equal(got, want) {
		t.Errorf("single sign-on links = %v, want %v", got, want)
	}
	if got, want := db.texts(`SELECT id::text FROM users WHERE email_managed_by IS NOT NULL`), sorted(admin); !slices.Equal(got, want) {
		t.Errorf("accounts whose address single sign-on manages = %v, want %v", got, want)
	}
	if got, want := db.texts(`SELECT secret_ciphertext || ' ' || recovery_code_hashes::text FROM user_totp`), []string{`current []`, `same ["code 2"]`}; !slices.Equal(got, want) {
		t.Errorf("two-step methods = %v, want the ones just before the restore, %v", got, want)
	}
	if strings.Contains(logs.String(), "backups.administrator_kept") {
		t.Errorf("logged that an administrator was kept although one was left:\n%s", logs)
	}
}

func TestRestoreNeverLeavesTheSiteWithoutAnAdministrator(t *testing.T) {
	editor := auth.RoleEditor
	for _, tc := range []struct {
		name string
		// before sets the site up for the backup and since changes it afterwards.
		// since returns who starts the restore and who must be able to sign in.
		before func(site) []uuid.UUID
		since  func(site, *auth.Store, []uuid.UUID) (starter, kept uuid.UUID)
	}{
		{"who was an editor in the backup", func(db site) []uuid.UUID {
			return []uuid.UUID{db.user("administrator"), db.user("editor")}
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, uuid.UUID) {
			db.exec(`UPDATE users SET role = 'administrator', password_hash = 'new' WHERE id = $1`, ids[1])
			if _, err := users.DeactivateUser(db.Context(), ids[0]); err != nil {
				db.Fatal(err)
			}
			return ids[1], ids[1]
		}},
		{"who is not in the backup and has another account's address", func(db site) []uuid.UUID {
			return []uuid.UUID{db.user("administrator")}
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, uuid.UUID) {
			starter := db.user("administrator")
			db.exec(`UPDATE users SET password_hash = NULL, avatar_media_id = NULL WHERE id = $1`, starter)
			db.addPasskey(starter)
			db.addIdentity(starter)
			db.setTwoStep(starter, "secret")
			var email string
			if err := db.pool.QueryRow(db.Context(), `SELECT email FROM users WHERE id = $1`, ids[0]).Scan(&email); err != nil {
				db.Fatal(err)
			}
			if err := users.DeleteUser(db.Context(), ids[0]); err != nil {
				db.Fatal(err)
			}
			db.exec(`UPDATE users SET email = $2 WHERE id = $1`, starter, email)
			return starter, starter
		}},
		{"whose only way to sign in is newer than the backup", func(db site) []uuid.UUID {
			admin := db.user("administrator")
			db.exec(`UPDATE users SET password_hash = NULL WHERE id = $1`, admin)
			db.addPasskey(admin)
			return []uuid.UUID{admin}
		}, func(db site, _ *auth.Store, ids []uuid.UUID) (uuid.UUID, uuid.UUID) {
			db.exec(`DELETE FROM passkey_credentials`)
			db.addPasskey(ids[0])
			return ids[0], ids[0]
		}},
		{"other than one demoted while the restore waited", func(db site) []uuid.UUID {
			return []uuid.UUID{db.user("administrator"), db.user("editor")}
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, uuid.UUID) {
			db.exec(`UPDATE users SET role = 'administrator' WHERE id = $1`, ids[1])
			if _, err := users.UpdateUser(db.Context(), ids[0], auth.UserChange{Role: &editor}); err != nil {
				db.Fatal(err)
			}
			return ids[0], ids[1]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, pool, _ := newTestStore(t)
			db, logs := site{t, pool}, captureLogs(t)
			ids := tc.before(db)
			backupID := backUp(t, s, pool)
			starter, kept := tc.since(db, auth.NewStore(pool), ids)
			signIn := `SELECT coalesce(password_hash, '-') || ' ' || email || ' ' || coalesce(email_managed_by, '-') FROM users WHERE id = $1
				UNION ALL SELECT 'passkey ' || id FROM passkey_credentials WHERE user_id = $1
				UNION ALL SELECT 'handle ' || encode(handle, 'hex') FROM passkey_handles WHERE user_id = $1
				UNION ALL SELECT 'link ' || id FROM user_identities WHERE user_id = $1
				UNION ALL SELECT 'two-step ' || secret_ciphertext FROM user_totp WHERE user_id = $1`
			want := db.texts(signIn, kept)
			restoreAs(t, s, pool, starter, backupID)
			if got := db.texts(`SELECT id::text FROM users WHERE role = 'administrator' AND deactivated_at IS NULL`); !slices.Equal(got, sorted(kept)) {
				t.Errorf("active administrators = %v, want %v", got, kept)
			}
			if got := db.texts(signIn, kept); !slices.Equal(got, want) {
				t.Errorf("the administrator signs in with %v, want %v as just before the restore", got, want)
			}
			if !strings.Contains(logs.String(), "event=backups.administrator_kept") || !strings.Contains(logs.String(), "user_id="+kept.String()) {
				t.Errorf("the log does not name the administrator that was kept:\n%s", logs)
			}
		})
	}
}

// The command is the one in docs/guides/backups.md.
func TestCommandForAPointInTimeRecovery(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	guide, err := os.ReadFile("../../../docs/guides/backups.md")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile("(?s)```sh\n(psql -1 .*?)```").FindSubmatch(guide)
	if block == nil {
		t.Fatal("the guide has no psql command for a recovered database")
	}
	addSession(t, pool)
	credentials := addCredentials(t, pool)
	id := uuid.New()
	if err := s.driver.Put(t.Context(), "backups/"+id.String()+".dump", strings.NewReader("dump"), 4, "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	db.exec(`INSERT INTO backups (id, kind, status) VALUES ($1, 'manual', 'running')`, id)
	before, err := deploy.LatestPurgeGeneration(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}

	cc := pool.Config().ConnConfig
	cmd := exec.CommandContext(t.Context(), "bash", "-c", string(block[1]))
	cmd.Dir = "../../.."
	cmd.Env = append(os.Environ(), "PGHOST="+cc.Host, "PGPORT="+strconv.Itoa(int(cc.Port)), "PGUSER="+cc.User, "PGPASSWORD="+cc.Password, "PGDATABASE="+cc.Database)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := countSessions(t, pool); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
	for _, c := range credentials {
		if c.works(pool) == nil {
			t.Errorf("%s works after the command", c.name)
		}
	}
	after, err := deploy.LatestPurgeGeneration(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	if after < uint64(time.Now().Add(-time.Hour).UnixMilli()) {
		t.Errorf("purge generation = %d, was %d; a shared cache can have seen it", after, before)
	}
	s.cfg.Retention = 0
	if err := NewMaintenanceWorker(s).Work(t.Context(), &river.Job[MaintenanceArgs]{JobRow: &rivertype.JobRow{}}); err != nil {
		t.Fatal(err)
	}
	if b, err := s.Get(t.Context(), id); err != nil || b.Status != "failed" || !fileStored(t, s.driver, id) {
		t.Errorf("backup = %+v, err %v, file stored %v; want it failed and its file kept", b, err, fileStored(t, s.driver, id))
	}
}

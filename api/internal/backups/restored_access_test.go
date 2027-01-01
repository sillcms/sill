package backups

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/previews"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

const appClient = "restore-test-app"

// credential is one way into the site and the way it ends.
type credential struct {
	name  string
	works func(*pgxpool.Pool) error
	end   func() error
}

// addCredentials gives the site one credential of each kind that lasts, each
// with a user of its own.
func addCredentials(t *testing.T, pool *pgxpool.Pool) []credential {
	t.Helper()
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	users, links := auth.NewStore(pool), previews.NewStore(pool)
	entry := uuid.New()
	exec(`INSERT INTO entries (id, type, slug, lang, translation_group, status, title) VALUES ($1, 'post', $2, 'en', $1, 'draft', 'Draft')`,
		entry, "draft-"+entry.String())
	exec(`INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'App', '{}') ON CONFLICT DO NOTHING`, appClient)

	apiToken := func() (uuid.UUID, uuid.UUID, string) {
		t.Helper()
		user := testdb.User(t, pool, "administrator")
		plain, token, err := users.CreateToken(ctx, user, "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		return user, token.ID, plain
	}
	apiTokenWorks := func(plain string) func(*pgxpool.Pool) error {
		return func(pool *pgxpool.Pool) error {
			_, _, err := auth.NewStore(pool).ResolveToken(ctx, plain)
			return err
		}
	}
	app := func() (user uuid.UUID, access, refresh string) {
		t.Helper()
		user, family := testdb.User(t, pool, "administrator"), uuid.New()
		access, refresh = "access-"+family.String(), "refresh-"+family.String()
		accessHash, refreshHash := auth.HashToken(access), auth.HashToken(refresh)
		exec(`INSERT INTO oauth_access_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
			VALUES ($1, $2, $3, $4, '{}', now() + interval '1 hour')`, accessHash[:], family, user, appClient)
		exec(`INSERT INTO oauth_refresh_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
			VALUES ($1, $2, $3, $4, '{}', now() + interval '1 day')`, refreshHash[:], family, user, appClient)
		return user, access, refresh
	}
	refreshWorks := func(refresh string) func(*pgxpool.Pool) error {
		return func(pool *pgxpool.Pool) error {
			_, err := auth.NewStore(pool).RotateRefreshToken(ctx, refresh, appClient)
			return err
		}
	}
	shareLink := func(creator *auth.User) (uuid.UUID, func(*pgxpool.Pool) error) {
		t.Helper()
		link, plain, err := links.Create(ctx, entry, creator, nil)
		if err != nil {
			t.Fatal(err)
		}
		return link.ID, func(pool *pgxpool.Pool) error {
			_, err := previews.NewStore(pool).Open(ctx, plain)
			return err
		}
	}

	owner, tokenID, token := apiToken()
	leaver, _, leaversToken := apiToken()
	accessUser, access, _ := app()
	revokedUser, _, revokedRefresh := app()
	_, _, rotatedRefresh := app()
	noEmail := false
	invite, inviteURL, err := users.CreateInvite(ctx, owner, auth.InviteInput{Email: uuid.NewString() + "@example.com", Role: "editor", SendEmail: &noEmail})
	if err != nil {
		t.Fatal(err)
	}
	_, inviteToken, _ := strings.Cut(inviteURL, "#token=")
	link, linkWorks := shareLink(&auth.User{ID: owner})
	linkUser, linkTokenID, _ := apiToken()
	_, tokensLinkWorks := shareLink(&auth.User{ID: linkUser, APITokenID: &linkTokenID})

	return []credential{
		{"API token", apiTokenWorks(token), func() error { _, err := users.RevokeToken(ctx, owner, tokenID); return err }},
		{"API token of a deactivated user", apiTokenWorks(leaversToken), func() error {
			_, err := pool.Exec(ctx, `UPDATE users SET deactivated_at = now() WHERE id = $1`, leaver)
			return err
		}},
		{"app access token", func(pool *pgxpool.Pool) error {
			_, err := auth.NewStore(pool).ResolveOAuthToken(ctx, access)
			return err
		}, func() error { return users.RevokeOAuthGrant(ctx, accessUser, appClient) }},
		{"app refresh token", refreshWorks(revokedRefresh), func() error { return users.RevokeOAuthGrant(ctx, revokedUser, appClient) }},
		{"used app refresh token", refreshWorks(rotatedRefresh), func() error {
			_, err := users.RotateRefreshToken(ctx, rotatedRefresh, appClient)
			return err
		}},
		{"invitation", func(pool *pgxpool.Pool) error {
			_, err := auth.NewStore(pool).LookupInvite(ctx, inviteToken)
			return err
		}, func() error { return users.RevokeInvite(ctx, invite.ID) }},
		{"share link", linkWorks, func() error {
			_, err := links.Revoke(ctx, entry, link)
			return err
		}},
		{"share link made with an API token", tokensLinkWorks, func() error { _, err := users.RevokeToken(ctx, linkUser, linkTokenID); return err }},
	}
}

var singleUseTables = []string{"password_reset_tokens", "email_changes", "oauth_authorization_codes", "oidc_sign_in_states", "passkey_challenges"}

// addSingleUse adds a row to each of singleUseTables that does not depend on a
// session.
func addSingleUse(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	user := testdb.User(t, pool, "administrator")
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'App', '{}') ON CONFLICT DO NOTHING`, appClient); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO password_reset_tokens (id, user_id, token_hash, expires_at) VALUES ($1, $1, 'reset', now() + interval '1 day')`,
		`INSERT INTO email_changes (user_id, new_email, token_hash, expires_at) VALUES ($1, 'new@example.com', 'email', now() + interval '1 day')`,
		`INSERT INTO oauth_authorization_codes (code_hash, client_id, user_id, redirect_uri, scopes, code_challenge, expires_at)
			VALUES ('code', '` + appClient + `', $1, 'https://app.example', '{}', 'x', now() + interval '1 day')`,
		`INSERT INTO oidc_sign_in_states (state_hash, binding_hash, sealed, redirect_to, expires_at)
			VALUES (convert_to($1::uuid::text, 'UTF8'), 'b', 's', '/', now() + interval '1 day')`,
		`INSERT INTO passkey_challenges (challenge, ceremony, user_id, data, expires_at) VALUES ('c', 'login', $1, '{}', now() + interval '1 day')`,
	} {
		if _, err := pool.Exec(t.Context(), sql, user); err != nil {
			t.Fatal(err)
		}
	}
}

func countRowsIn(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRestoreKeepsWhatHadEndedEnded(t *testing.T) {
	s, pool, _ := newTestStore(t)
	kept, ended := addCredentials(t, pool), addCredentials(t, pool)
	addSingleUse(t, pool)
	backupID := backUp(t, s, pool)
	for _, c := range ended {
		if err := c.end(); err != nil {
			t.Fatalf("end the %s: %v", c.name, err)
		}
	}
	if _, err := runRestore(t, s, pool, backupID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	for _, c := range kept {
		if err := c.works(pool); err != nil {
			t.Errorf("%s that worked just before the restore: %v", c.name, err)
		}
	}
	for _, c := range ended {
		if err := c.works(pool); err == nil {
			t.Errorf("%s that had ended before the restore works again", c.name)
		}
	}
	for _, table := range singleUseTables {
		if n := countRowsIn(t, pool, table); n != 0 {
			t.Errorf("%s has %d rows after the restore, want 0", table, n)
		}
	}
}

// The tokens are revoked with the restore's COMMIT, not in a later step that a
// stopped server would skip.
func TestReplacedDatabaseNeverHoldsAnEndedToken(t *testing.T) {
	s, pool, _ := newTestStore(t)
	ended := addCredentials(t, pool)
	backupID := backUp(t, s, pool)
	for _, c := range ended {
		if err := c.end(); err != nil {
			t.Fatalf("end the %s: %v", c.name, err)
		}
	}
	id := interruptedRestore(t, s, pool)
	path, list := fetchForRestore(t, s, backupID)
	if err := s.replaceDatabase(t.Context(), takeLockOnly(t, pool), id, path, list); err != nil {
		t.Fatal(err)
	}
	for _, c := range ended {
		if err := c.works(pool); err == nil {
			t.Errorf("%s that had ended before the restore works once the database is replaced", c.name)
		}
	}
}

// takeLockOnly takes the operations lock without finishing interrupted runs.
func takeLockOnly(t *testing.T, pool *pgxpool.Pool) opsLock {
	t.Helper()
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	lock := opsLock{conn: conn}
	t.Cleanup(lock.release)
	if err := conn.QueryRow(t.Context(), `SELECT pg_backend_pid() FROM pg_advisory_lock($1)`, opsLockKey).Scan(&lock.pid); err != nil {
		t.Fatal(err)
	}
	return lock
}

// scratchTarget creates an empty database and returns its URL.
func scratchTarget(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	name := "cms_script_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := pool.Exec(t.Context(), `CREATE DATABASE `+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP DATABASE `+quoted+` WITH (FORCE)`); err != nil {
			t.Error(err)
		}
	})
	u, err := url.Parse(pool.Config().ConnString())
	if err != nil {
		t.Fatal("parse test database URL")
	}
	u.Path = "/" + name
	return u.String()
}

func runRestoreScript(t *testing.T, target string, args ...string) (*pgxpool.Pool, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{"../../../scripts/restore.sh"}, args...)...)
	cmd.Env = append(os.Environ(), "RESTORE_DATABASE_URL="+target, "DATABASE_URL=")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("scripts/restore.sh: %v\n%s", err, out.String())
	}
	restored, err := pgxpool.New(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restored.Close)
	return restored, out.String()
}

func TestRestoreScriptEndsTheDumpsSignInsAndTokens(t *testing.T) {
	s, pool, _ := newTestStore(t)
	addSession(t, pool)
	if _, err := pool.Exec(t.Context(), `INSERT INTO network_access (mode, networks) VALUES ('watch', '[{"id":"office","name":"Office","range":"192.0.2.0/24","use":"all"}]')`); err != nil {
		t.Fatal(err)
	}
	credentials := addCredentials(t, pool)
	addSingleUse(t, pool)
	// The admin takes this backup while its own row says it is running.
	backupID := backUp(t, s, pool)
	b, dump, err := s.fetch(t.Context(), backupID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(dump) })
	generation, err := deploy.LatestPurgeGeneration(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, says         string
		args               []string
		signedOut, revoked bool
	}{
		{"by default", "revoked every API token, app grant, invitation and share link", nil, true, true},
		{"with --keep-tokens", "--keep-tokens kept the API tokens", []string{"--keep-tokens"}, true, false},
		{"with --exact", "started the days of the trash again and marked a backup listed as running failed", []string{"--exact"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restored, out := runRestoreScript(t, scratchTarget(t, pool), append(tc.args, dump)...)
			if !strings.Contains(out, tc.says) {
				t.Errorf("output does not say %q:\n%s", tc.says, out)
			}
			var mode string
			if err := restored.QueryRow(t.Context(), `SELECT mode FROM network_access`).Scan(&mode); err != nil || mode != "watch" {
				t.Errorf("restored network access mode = %q, err %v; want the dump's watch rule", mode, err)
			}
			if listed := strings.Contains(out, "accounts that were deactivated or deleted"); listed != tc.signedOut {
				t.Errorf("output lists what to check = %v, want %v:\n%s", listed, tc.signedOut, out)
			}
			for _, table := range append([]string{"admin_sessions"}, singleUseTables...) {
				if n := countRowsIn(t, restored, table); (n == 0) != tc.signedOut {
					t.Errorf("%s has %d rows, want them deleted = %v", table, n, tc.signedOut)
				}
			}
			for _, c := range credentials {
				if err := c.works(restored); (err != nil) != tc.revoked {
					t.Errorf("%s: %v, want it revoked = %v", c.name, err, tc.revoked)
				}
			}
			after, err := deploy.LatestPurgeGeneration(t.Context(), restored)
			if err != nil {
				t.Fatal(err)
			}
			// Past the generation that later purges on this site can have reached.
			if moved := after > generation+1_000_000; moved != tc.signedOut {
				t.Errorf("purge generation = %d, was %d in the dump; want it moved = %v", after, generation, tc.signedOut)
			}
			if tc.signedOut {
				purges, err := deploy.ReadPurgeGenerations(t.Context(), restored)
				if err != nil {
					t.Fatal(err)
				}
				var site uint64
				for _, p := range purges {
					if p.Tag == "site" {
						site = p.Generation
					}
				}
				if site != after {
					t.Errorf("the whole site is purged at generation %d, want %d", site, after)
				}
			}

			// Recovery also marks the backup failed, but it gives the file a day on
			// which it is deleted. A row without one shows that the script did it.
			scriptFailedIt := func(when string) {
				t.Helper()
				var status, reason string
				var finished, expires *time.Time
				if err := restored.QueryRow(t.Context(), `SELECT status, error, finished_at, expires_at FROM backups WHERE id = $1`, backupID).
					Scan(&status, &reason, &finished, &expires); err != nil {
					t.Fatal(err)
				}
				if status != "failed" || reason != "the backup stopped before it finished" || finished == nil || expires != nil {
					t.Errorf("%s the restored backup is %s (%q), finished %v, expires %v; want the script to have marked it failed, with no expiry", when, status, reason, finished, expires)
				}
			}
			scriptFailedIt("before the server starts")
			next := NewStore(restored, s.jobs, s.driver, Config{Media: s.driver})
			if err := NewMaintenanceWorker(next).Work(t.Context(), &river.Job[MaintenanceArgs]{JobRow: &rivertype.JobRow{}}); err != nil {
				t.Fatal(err)
			}
			scriptFailedIt("after the server started")
			f, err := s.driver.Open(t.Context(), b.fileKey)
			if err != nil {
				t.Fatalf("the restored backup's file is gone after the server started: %v", err)
			}
			_ = f.Close()
		})
	}
}

func fileStored(t *testing.T, driver storage.Driver, id uuid.UUID) bool {
	t.Helper()
	f, err := driver.Open(t.Context(), "backups/"+id.String()+".dump")
	if err == nil {
		_ = f.Close()
	}
	return err == nil
}

func TestBackupWithoutARowLeavesNoFile(t *testing.T) {
	requireTools(t)
	s, pool, _ := newTestStore(t)
	files := s.driver
	id := queueBackupRow(t, pool)
	s.driver = stoppedAfterPut{files, func(context.Context) {
		if !fileStored(t, files, id) {
			t.Error("the backup stored no file")
		}
		if _, err := pool.Exec(t.Context(), `DELETE FROM backups WHERE id = $1`, id); err != nil {
			t.Error(err)
		}
	}}
	if err := workBackup(t.Context(), s, id); err == nil {
		t.Error("the backup job succeeded without its row")
	}
	if fileStored(t, files, id) {
		t.Error("the file of a backup without a row is still stored")
	}
}

// A database recovered or copied while its backup ran still says so, although
// the backup finished.
func TestRecoveryKeepsAStoredBackupForTheRetention(t *testing.T) {
	s, pool, _ := newTestStore(t)
	unfinished, finished, unstored := uuid.New(), uuid.New(), uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind, status) VALUES ($1, 'pre_restore', 'running')`, unstored); err != nil {
		t.Fatal(err)
	}
	for id, status := range map[uuid.UUID]string{unfinished: "running", finished: "succeeded"} {
		key := "backups/" + id.String() + ".dump"
		if err := s.driver.Put(t.Context(), key, strings.NewReader("dump"), 4, "application/octet-stream"); err != nil {
			t.Fatal(err)
		}
		if status == "running" {
			key = ""
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind, status, file_key, expires_at)
			VALUES ($1, 'manual', $2, $3, now() + interval '1 day')`, id, status, key); err != nil {
			t.Fatal(err)
		}
	}
	maintain := func() {
		t.Helper()
		if err := NewMaintenanceWorker(s).Work(t.Context(), &river.Job[MaintenanceArgs]{JobRow: &rivertype.JobRow{}}); err != nil {
			t.Fatal(err)
		}
	}
	maintain()
	if !fileStored(t, s.driver, unfinished) {
		t.Error("the file of a backup that was marked running is gone")
	}
	b, err := s.Get(t.Context(), unfinished)
	if err != nil || b.Status != "failed" || b.Downloadable {
		t.Errorf("unfinished backup = %+v, err %v; want failed", b, err)
	}
	if b.ExpiresAt == nil || time.Until(*b.ExpiresAt) < s.cfg.Retention-time.Minute {
		t.Errorf("the file expires at %v, want it kept for %v", b.ExpiresAt, s.cfg.Retention)
	}
	if b, err := s.Get(t.Context(), unstored); err != nil || b.Status != "failed" || b.fileKey != "" {
		t.Errorf("backup without a file = %+v, err %v; want failed and no file named", b, err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE backups SET expires_at = now() WHERE id = $1`, unfinished); err != nil {
		t.Fatal(err)
	}
	maintain()
	if fileStored(t, s.driver, unfinished) {
		t.Error("the file is still stored after the retention")
	}
	if !fileStored(t, s.driver, finished) {
		t.Error("recovery deleted the file of a finished backup")
	}
}

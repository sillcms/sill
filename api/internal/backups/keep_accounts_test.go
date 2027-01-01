package backups

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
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

// onlyLink leaves user a single sign-on link as the only way to sign in.
func (s site) onlyLink(user uuid.UUID) {
	s.Helper()
	s.exec(`UPDATE users SET password_hash = NULL WHERE id = $1`, user)
	s.addIdentity(user)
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

// signIn lists what the database holds about how the accounts sign in, and the
// site's rules for it.
func (s site) signIn(accounts ...uuid.UUID) []string {
	s.Helper()
	return s.texts(`SELECT 'account ' || to_jsonb(t)::text FROM
			(SELECT id, email, email_managed_by, password_hash, password_changed_at FROM users) t WHERE id = ANY($1)
		UNION ALL SELECT 'two-step ' || to_jsonb(t)::text FROM user_totp t WHERE user_id = ANY($1)
		UNION ALL SELECT 'handle ' || to_jsonb(t)::text FROM passkey_handles t WHERE user_id = ANY($1)
		UNION ALL SELECT 'passkey ' || to_jsonb(t)::text FROM passkey_credentials t WHERE user_id = ANY($1)
		UNION ALL SELECT 'link ' || to_jsonb(t)::text FROM user_identities t WHERE user_id = ANY($1)
		UNION ALL SELECT 'two-step rule ' || to_jsonb(t)::text FROM two_factor_policy t
		UNION ALL SELECT 'single sign-on rule ' || to_jsonb(t)::text FROM oidc_policy t
		UNION ALL SELECT 'password rule ' || to_jsonb(t)::text FROM password_policy t
		UNION ALL SELECT 'session rule ' || to_jsonb(t)::text FROM session_policy t`, accounts)
}

func (s site) wantSignIn(before []string, accounts ...uuid.UUID) {
	s.Helper()
	after := s.signIn(accounts...)
	for _, v := range before {
		if !slices.Contains(after, v) {
			s.Errorf("the restore changed or removed %s", v)
		}
	}
	for _, v := range after {
		if !slices.Contains(before, v) {
			s.Errorf("the restore brought back %s", v)
		}
	}
}

func keptInLog(logs *syncBuffer) []string {
	var ids []string
	for _, line := range regexp.MustCompile(`event=backups\.administrator_kept .*user_id=(\S+)`).FindAllStringSubmatch(logs.String(), -1) {
		ids = append(ids, line[1])
	}
	slices.Sort(ids)
	return ids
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
	backupID := backUp(t, s, pool)

	setRole(demoted, auth.RoleEditor)
	setRole(promoted, auth.RoleAdministrator)
	no := false
	must(users.UpdateUser(t.Context(), withdrawn, auth.UserChange{CanPublish: &no}))
	must(users.DeactivateUser(t.Context(), disabled))
	if _, err := users.DeleteUser(t.Context(), deleted); err != nil {
		t.Fatal(err)
	}
	must(users.ReactivateUser(t.Context(), reactivated))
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
	if strings.Contains(logs.String(), "backups.administrator_kept") {
		t.Errorf("logged that an administrator was kept although one was left:\n%s", logs)
	}
}

// The roles are those from just before the restore, and each account keeps the
// lower of its two roles as they are now.
func TestRestoreGivesNobodyMoreThroughACustomRole(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	role := func(key string, capabilities ...auth.Capability) {
		t.Helper()
		db.exec(`INSERT INTO roles (key, label, capabilities) VALUES ($1, 'Name of ' || $1, $2)
			ON CONFLICT (key) DO UPDATE SET capabilities = excluded.capabilities, updated_at = now()`, key, capabilities)
	}
	invite := func(key, state string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		db.exec(`INSERT INTO user_invites (id, email, role, expires_at, email_status, revoked_at)
			VALUES ($1, $1::uuid::text || '@example.test', $2, now() + interval '1 day', 'sent', CASE WHEN $3 = 'revoked' THEN now() END)`, id, key, state)
		return id
	}
	draft := []auth.Capability{auth.CapEntriesRead, auth.CapEntriesCreate, auth.CapEntriesEditOwn, auth.CapEntriesDeleteOwn, auth.CapTokensManageOwn, auth.CapPreferencesManageOwn}
	role("desk", append(draft, auth.CapEntriesEditAny, auth.CapMenusManage)...)
	role("library", auth.CapEntriesRead, auth.CapTokensManageOwn, auth.CapPreferencesManageOwn, auth.CapMediaUpload)
	role("menus", append(draft, auth.CapMenusManage)...)
	role("gone", append(draft, auth.CapTermsManage)...)
	role("reused", append(draft, auth.CapEntriesEditAny)...)

	admin := db.user("administrator")
	same, raised, lowered := db.user("desk"), db.user("menus"), db.user("desk")
	apart, apartFromLibrary, wasGone, wasGoneNowLibrary := db.user("author"), db.user("menus"), db.user("gone"), db.user("gone")
	wasReplaced, deletedWithReplaced := db.user("reused"), db.user("reused")
	deleted := db.user("gone")
	closed, sent, sentForReplaced := invite("gone", "revoked"), invite("gone", "sent"), invite("reused", "sent")
	backupID := backUp(t, s, pool)

	role("desk", append(draft, auth.CapMenusManage)...)
	db.exec(`UPDATE roles SET label = CASE key WHEN 'desk' THEN 'Name of menus' ELSE 'Name of desk' END || ' now' WHERE key IN ('desk', 'menus')`)
	role("new", append(draft, auth.CapRedirectsManage)...)
	db.exec(`UPDATE users SET role = 'editor' WHERE id = $1`, raised)
	db.exec(`UPDATE users SET role = 'contributor' WHERE id = $1`, lowered)
	db.exec(`UPDATE users SET role = 'new' WHERE id = $1`, apart)
	db.exec(`UPDATE users SET role = 'library' WHERE id = ANY($1)`, []uuid.UUID{apartFromLibrary, wasGoneNowLibrary})
	db.exec(`UPDATE users SET role = 'new' WHERE id = $1`, wasGone)
	db.exec(`UPDATE users SET role = 'editor' WHERE id = $1`, wasReplaced)
	db.exec(`DELETE FROM users WHERE id = ANY($1)`, []uuid.UUID{deleted, deletedWithReplaced})
	db.exec(`UPDATE user_invites SET revoked_at = now() WHERE id = ANY($1)`, []uuid.UUID{sent, sentForReplaced})
	db.exec(`DELETE FROM roles WHERE key IN ('gone', 'reused')`)
	role("reused", auth.CapEntriesRead, auth.CapMenusManage)
	before := db.texts(`SELECT to_jsonb(r)::text FROM roles r`)
	restoreAs(t, s, pool, admin, backupID)

	if after := db.texts(`SELECT to_jsonb(r)::text FROM roles r`); !slices.Equal(after, before) {
		t.Errorf("roles after the restore:\n%s\nwant those from just before it:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
	for _, tc := range []struct {
		name string
		id   uuid.UUID
		want string
	}{
		{"with the same role", same, "desk"},
		{"with a role that holds more now", raised, "menus"},
		{"with a role that holds less now", lowered, "contributor"},
		{"whose two roles each hold something more", apart, "contributor"},
		{"who can do less than a contributor now", apartFromLibrary, "library"},
		{"whose role was deleted", wasGone, "contributor"},
		{"whose role was deleted and who can do less than a contributor now", wasGoneNowLibrary, "library"},
		{"whose role was deleted and its key used again", wasReplaced, "contributor"},
		{"who is only in the backup", deleted, "contributor, disabled"},
		{"who is only in the backup, with a key used again", deletedWithReplaced, "contributor, disabled"},
	} {
		if got := db.account(tc.id); got != tc.want {
			t.Errorf("account %s = %q after the restore, want %q", tc.name, got, tc.want)
		}
	}
	if got := db.texts(`SELECT coalesce(role, 'no role') || CASE WHEN revoked_at IS NULL THEN ', open' ELSE ', closed' END FROM user_invites WHERE id = ANY($1)`,
		[]uuid.UUID{closed, sent, sentForReplaced}); !slices.Equal(got, []string{"no role, closed", "no role, closed", "no role, closed"}) {
		t.Errorf("invitations with a deleted role = %v, want all closed and without a role", got)
	}
}

func TestRestoreChangesNobodysWayToSignIn(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db, users, logs := site{t, pool}, auth.NewStore(pool), captureLogs(t)
	admin, twoStep, swapped, other := db.user("administrator"), db.user("editor"), db.user("editor"), db.user("editor")
	disabled, linked, heir := db.user("editor"), db.user("author"), db.user("author")
	deleted := db.user("editor")
	db.exec(`UPDATE users SET password_hash = NULL, password_changed_at = NULL WHERE id = ANY($1)`, []uuid.UUID{admin, linked})
	used, removed := db.addPasskey(admin), db.addPasskey(admin)
	db.addPasskey(disabled)
	db.addPasskey(deleted)
	db.addIdentity(linked)
	identity := db.addIdentity(deleted)
	db.setTwoStep(admin, "removed since")
	db.setTwoStep(twoStep, "same", "code 1", "code 2")
	db.setTwoStep(deleted, "deleted")
	backupID := backUp(t, s, pool)

	db.exec(`DELETE FROM passkey_credentials WHERE id = $1`, removed)
	db.exec(`UPDATE passkey_credentials SET sign_count = 7, clone_warning = true WHERE id = $1`, used)
	db.addPasskey(admin)
	db.exec(`DELETE FROM user_totp WHERE user_id = $1`, admin)
	db.exec(`UPDATE user_totp SET recovery_code_hashes = '["code 2"]', last_used_step = 9 WHERE user_id = $1`, twoStep)
	db.exec(`UPDATE users SET password_hash = 'new', password_changed_at = now() WHERE id = ANY($1)`, []uuid.UUID{twoStep, disabled})
	if _, err := users.DeactivateUser(t.Context(), disabled); err != nil {
		t.Fatal(err)
	}
	var address string
	if err := pool.QueryRow(t.Context(), `SELECT email FROM users WHERE id = $1`, deleted).Scan(&address); err != nil {
		t.Fatal(err)
	}
	if _, err := users.DeleteUser(t.Context(), deleted); err != nil {
		t.Fatal(err)
	}
	db.exec(`UPDATE users SET email = $2 WHERE id = $1`, heir, address)
	db.exec(`UPDATE user_identities SET id = $2, subject = $3 WHERE user_id = $1`, linked, uuid.New(), identity.String())
	db.exec(`UPDATE users SET email = 'moving@example.com' WHERE id = $1`, swapped)
	db.exec(`UPDATE users SET email = $2 WHERE id = $1`, other, swapped.String()+"@example.test")
	db.exec(`UPDATE users SET email = $2 WHERE id = $1`, swapped, other.String()+"@example.test")
	db.exec(`UPDATE two_factor_policy SET required_roles = '{author}'`)
	db.exec(`UPDATE oidc_policy SET allowed_domains = '{example.com}', link_verified_email = true`)
	db.exec(`UPDATE password_policy SET lockout_attempts = 3`)
	db.exec(`UPDATE session_policy SET idle_seconds = 600`)

	accounts := []uuid.UUID{admin, twoStep, swapped, other, disabled, linked, heir}
	before := db.signIn(accounts...)
	restoreAs(t, s, pool, admin, backupID)
	db.wantSignIn(before, accounts...)
	if got := db.account(deleted); got != "editor, disabled" {
		t.Errorf("deleted account = %q, want it disabled", got)
	}
	if got := db.texts(`SELECT 'password' FROM users WHERE id = $1 AND password_hash IS NOT NULL
		UNION ALL SELECT 'passkey' FROM passkey_credentials WHERE user_id = $1
		UNION ALL SELECT 'link' FROM user_identities WHERE user_id = $1
		UNION ALL SELECT 'two-step' FROM user_totp WHERE user_id = $1`, deleted); len(got) != 0 {
		t.Errorf("the restore gave the deleted account a %v", got)
	}
	if strings.Contains(logs.String(), "backups.administrator_kept") {
		t.Errorf("logged that an administrator was kept although one could sign in:\n%s", logs)
	}
}

func TestRestoreKeepsTheApprovalRuleAndTheWebhooks(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	addWebhook := func(url string) {
		t.Helper()
		db.exec(`WITH added AS (INSERT INTO webhook_endpoints (id, url, events, secret) VALUES ($1, $2, '{entry.published}', 'secret') RETURNING id)
			INSERT INTO webhook_deliveries (id, endpoint_id, event, payload) SELECT nextval('river_job_id_seq'), id, 'to ' || $2, '{}' FROM added`, uuid.New(), url)
	}
	admin := db.user("administrator")
	addWebhook("https://removed.example")
	icon := uuid.New()
	db.exec(`INSERT INTO media (id, storage_key, filename, mime, size, width, height, sha256)
		VALUES ($1, '2026/12/icon.png', 'icon.png', 'image/png', 1, 512, 512, '')`, icon)
	db.exec(`INSERT INTO site_settings (robots_txt, site_icon_id) VALUES ('in the backup', $1)`, icon)
	backupID := backUp(t, s, pool)
	db.exec(`DELETE FROM webhook_endpoints`)
	addWebhook("https://added.example")
	db.exec(`UPDATE site_settings SET require_approval = true, robots_txt = 'changed since', site_icon_id = NULL`)
	restoreAs(t, s, pool, admin, backupID)

	if got, want := db.texts(`SELECT url FROM webhook_endpoints`), []string{"https://added.example"}; !slices.Equal(got, want) {
		t.Errorf("webhooks after the restore = %v, want the ones from just before it, %v", got, want)
	}
	if got, want := db.texts(`SELECT event FROM webhook_deliveries`), []string{"to https://added.example"}; !slices.Equal(got, want) {
		t.Errorf("webhook deliveries after the restore = %v, want the ones from just before it, %v", got, want)
	}
	if got, want := db.texts(`SELECT robots_txt || ', approval ' || require_approval || ', icon ' || site_icon_id FROM site_settings`), []string{"in the backup, approval true, icon " + icon.String()}; !slices.Equal(got, want) {
		t.Errorf("settings after the restore = %v, want %v", got, want)
	}
}

func TestRestoreKeepsTheEmailSettings(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	settings := func() []string {
		t.Helper()
		return db.texts(`SELECT (to_jsonb(e) - 'updated_by')::text FROM email_settings e UNION ALL (SELECT (to_jsonb(m) - 'updated_by')::text FROM email_texts m ORDER BY key)`)
	}
	admin := db.user("administrator")
	db.exec(`INSERT INTO email_settings (sender_name, sender_address, reply_to, events_off) VALUES ('Old', 'left@example.com', 'left@example.com', '{}')`)
	db.exec(`INSERT INTO email_texts (key, subject, text) VALUES ('invite', 'Old', 'Old {link}'), ('password_reset', 'Restored since', '{link}')`)
	backupID := backUp(t, s, pool)
	writer := db.user("editor")
	db.exec(`UPDATE email_settings SET sender_name = 'News', sender_address = 'news@example.com', reply_to = '', events_off = '{token.expiring}', updated_by = $1`, writer)
	db.exec(`DELETE FROM email_texts WHERE key = 'password_reset'`)
	db.exec(`UPDATE email_texts SET subject = 'New', text = 'New {link}', updated_by = $1`, writer)
	before := settings()
	restoreAs(t, s, pool, admin, backupID)
	if after := settings(); !slices.Equal(after, before) {
		t.Errorf("email settings after the restore = %v, want the ones from just before it, %v", after, before)
	}
	if got := db.texts(`SELECT 'yes' FROM email_settings WHERE updated_by IS NULL
		UNION ALL SELECT 'yes' FROM email_texts WHERE updated_by IS NULL ORDER BY 1`); len(got) != 2 {
		t.Errorf("email change authors after the restore = %v, want both cleared because the backup does not have the user", got)
	}

	db.exec(`DELETE FROM email_settings`)
	db.exec(`DELETE FROM email_texts`)
	restoreAs(t, s, pool, admin, backupID)
	if after := settings(); len(after) != 0 {
		t.Errorf("the restore brought back the email settings %v of a site that has none", after)
	}
}

// The job queue, which has the mails that were refused, survives a restore. So does
// what is known about mails that came back.
func TestRestoreKeepsReturnedMailAndMarks(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	kept := func() []string {
		t.Helper()
		return db.texts(`SELECT to_jsonb(m)::text FROM sent_mails m UNION ALL SELECT to_jsonb(r)::text FROM mail_reports r
			UNION ALL SELECT to_jsonb(a)::text FROM marked_addresses a ORDER BY 1`)
	}
	add := func(address string) {
		t.Helper()
		db.exec(`INSERT INTO sent_mails (message_id, mail_key, to_address) VALUES ('id of ' || $1, 'invite', $1)`, address)
		db.exec(`INSERT INTO mail_reports (id, message_id, kind, reason) VALUES ('report on ' || $1, 'id of ' || $1, 'returned', 'No such user')`, address)
		db.exec(`INSERT INTO marked_addresses (id, address, kind, reason) VALUES (gen_random_uuid(), $1, 'returned', 'No such user')`, address)
	}
	admin := db.user("administrator")
	add("removed@example.com")
	backupID := backUp(t, s, pool)
	db.exec(`DELETE FROM mail_reports`)
	db.exec(`DELETE FROM sent_mails`)
	db.exec(`DELETE FROM marked_addresses`)
	add("added@example.com")
	before := kept()
	if len(before) != 3 {
		t.Fatalf("before the restore: %v, want a mail, a report and a mark", before)
	}
	restoreAs(t, s, pool, admin, backupID)
	if after := kept(); !slices.Equal(after, before) {
		t.Errorf("returned mail after the restore = %v, want what was there just before it, %v", after, before)
	}
}

// The daily mail about agents' drafts must not go out a second time because the
// backup is from before it.
func TestRestoreKeepsWhichDailyMailsWentOut(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	admin, removed := db.user("administrator"), db.user("editor")
	db.exec(`INSERT INTO email_settings (digest_day) VALUES ('2026-12-09')`)
	db.exec(`INSERT INTO draft_digests (user_id, day, status) SELECT id, '2026-12-09', 'queued' FROM users`)
	backupID := backUp(t, s, pool)
	db.exec(`UPDATE email_settings SET digest_day = '2026-12-10', events_off = '{drafts.digest}'`)
	db.exec(`UPDATE draft_digests SET day = '2026-12-10', status = 'sent', covered_until = '2026-12-10T08:00:00Z'`)
	db.exec(`DELETE FROM users WHERE id = $1`, removed)
	digests := func() []string {
		t.Helper()
		return db.texts(`SELECT to_jsonb(d)::text FROM draft_digests d UNION ALL SELECT digest_day::text || events_off::text FROM email_settings`)
	}
	before := digests()
	restoreAs(t, s, pool, admin, backupID)
	if after := digests(); !slices.Equal(after, before) {
		t.Errorf("daily mails after the restore = %v, want the ones from just before it, %v", after, before)
	}
}

// Only the person turns the daily mail about agents' drafts on, so a backup from
// when they had it must not.
func TestRestoreTurnsTheDailyMailOnForNobody(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	admin := db.user("administrator")
	const on, off, noEmail = `true, '{"drafts.digest":true}'`, `true, '{}'`, `false, '{"drafts.digest":true}'`
	people := []struct{ name, backup, running, want string }{
		{"on in both", on, on, "gets it"},
		{"turned off since", on, off, "email on, list off"},
		{"turned all email off since", on, noEmail, "email on, list off"},
		{"never saved a choice", on, "", "email on, list off"},
		{"all email off in both", noEmail, noEmail, "email off, list on"},
		{"turned on since", off, on, "email on, list off"},
	}
	ids := make([]uuid.UUID, len(people))
	save := func(id uuid.UUID, choice string) {
		t.Helper()
		db.exec(`DELETE FROM notification_preferences WHERE user_id = $1`, id)
		if choice != "" {
			db.exec(`INSERT INTO notification_preferences (user_id, quiet_start, quiet_end, email_enabled, email_events)
				VALUES ($1, 60, 120, `+choice+`)`, id)
		}
	}
	for i, p := range people {
		ids[i] = db.user("editor")
		save(ids[i], p.backup)
	}
	backupID := backUp(t, s, pool)
	for i, p := range people {
		save(ids[i], p.running)
	}
	db.exec(`UPDATE notification_preferences SET quiet_start = NULL, quiet_end = NULL`)
	restoreAs(t, s, pool, admin, backupID)
	for i, p := range people {
		got := db.texts(`SELECT CASE WHEN email_enabled AND email_events ? 'drafts.digest' THEN 'gets it'
			ELSE 'email ' || CASE WHEN email_enabled THEN 'on' ELSE 'off' END || ', list ' || CASE WHEN email_events ? 'drafts.digest' THEN 'on' ELSE 'off' END END
			FROM notification_preferences WHERE user_id = $1 AND quiet_start = 60`, ids[i])
		if !slices.Equal(got, []string{p.want}) {
			t.Errorf("%s: %q after the restore, want %q and the backup's quiet hours", p.name, got, p.want)
		}
	}
}

// The time to set up two-step sign-in is part of the site's rules, so a restore
// must not start it again or bring an older one back.
func TestRestoreKeepsTheTwoStepDeadlines(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	admin, editor, promoted := db.user("administrator"), db.user("editor"), db.user("author")
	times := func(accounts ...uuid.UUID) []string {
		t.Helper()
		return db.texts(`SELECT 'rule ' || to_jsonb(p)::text FROM two_factor_policy p
			UNION ALL SELECT 'role ' || to_jsonb(t)::text FROM (SELECT id, role, role_since, method_off_since, two_factor_reminded_at FROM users) t WHERE id = ANY($1)`, accounts)
	}
	db.exec(`UPDATE users SET role_since = now() - interval '300 days'`)
	backupID := backUp(t, s, pool)
	db.exec(`UPDATE two_factor_policy SET required_roles = '{editor}', grace_days = 14, required_since = '{"editor": "2026-03-01T12:00:00+00:00"}'`)
	db.exec(`UPDATE users SET role_since = now() - interval '3 days', method_off_since = now() - interval '5 days', two_factor_reminded_at = now() - interval '1 hour' WHERE id = $1`, editor)
	db.exec(`UPDATE users SET role = 'editor', role_since = now() - interval '2 days' WHERE id = $1`, promoted)
	before := times(admin, editor)
	restoreAs(t, s, pool, admin, backupID)
	if after := times(admin, editor); !slices.Equal(after, before) {
		t.Errorf("after the restore:\n%s\nwant what was there just before it:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
	if got := db.texts(`SELECT role || ' for ' || extract(day FROM now() - role_since) || ' days' FROM users WHERE id = $1`, promoted); !slices.Equal(got, []string{"author for 300 days"}) {
		t.Errorf("an account that the restore put back a role = %v, want the role with its own time", got)
	}
}

// The backup's own trusted browsers must not come back, and a browser trusted
// since then asks for the second step again, like everyone who is signed out. The
// rules for them stay those of the running site.
func TestRestoreEndsTheTrustInEveryBrowser(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	admin, editor := db.user("administrator"), db.user("editor")
	trust := func(user uuid.UUID) {
		t.Helper()
		db.exec(`INSERT INTO trusted_browsers (id, user_id, token_hash, expires_at) VALUES ($1, $2, uuid_send($1), now() + interval '30 days')`, uuid.New(), user)
	}
	db.exec(`UPDATE two_factor_policy SET allow_trusted_browsers = true`)
	trust(editor)
	backupID := backUp(t, s, pool)
	trust(admin)
	db.exec(`UPDATE two_factor_policy SET allow_trusted_browsers = false, app_off_since = '2026-03-01T12:00:00Z'`)
	rule := func() []string { return db.texts(`SELECT to_jsonb(p)::text FROM two_factor_policy p`) }
	before := rule()
	restoreAs(t, s, pool, admin, backupID)
	if left := db.texts(`SELECT user_id::text FROM trusted_browsers`); len(left) != 0 {
		t.Errorf("browsers of %v are trusted after the restore, want none", left)
	}
	if after := rule(); !slices.Equal(after, before) {
		t.Errorf("rules after the restore = %v, want those just before it, %v", after, before)
	}
}

func TestPasswordChangedAfterTheBackupStays(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db, users := site{t, pool}, auth.NewStore(pool)
	const old, current = "a password from the backup", "a password from after it"
	setPassword := func(id uuid.UUID, password string) (email string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT email FROM users WHERE id = $1`, id).Scan(&email); err != nil {
			t.Fatal(err)
		}
		token, _, err := users.CreateResetToken(t.Context(), email)
		if err != nil {
			t.Fatal(err)
		}
		if err := users.ResetPassword(t.Context(), token, password); err != nil {
			t.Fatal(err)
		}
		return email
	}
	admin, editor := db.user("administrator"), db.user("editor")
	setPassword(admin, old)
	setPassword(editor, old)
	db.setTwoStep(editor, "secret")
	backupID := backUp(t, s, pool)
	emails := []string{setPassword(admin, current), setPassword(editor, current)}
	db.exec(`DELETE FROM user_totp`)
	restoreAs(t, s, pool, admin, backupID)

	for i, name := range []string{"the only administrator", "an editor who then turned two-step sign-in off"} {
		if _, err := users.Login(t.Context(), emails[i], current, auth.LoginMetadata{}); err != nil {
			t.Errorf("%s signs in with the password from just before the restore: %v", name, err)
		}
		if _, err := users.Login(t.Context(), emails[i], old, auth.LoginMetadata{}); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Errorf("%s signs in with the password in the backup: err = %v, want ErrInvalidCredentials", name, err)
		}
	}
}

// holdPgRestore keeps the pg_restore of the next restore from writing its first
// statement until the test calls the func it returns.
func holdPgRestore(t *testing.T) (resume func()) {
	t.Helper()
	real, err := exec.LookPath("pg_restore")
	if err != nil {
		t.Skip("pg_restore is not installed")
	}
	bin := t.TempDir()
	resumed := filepath.Join(bin, "resumed")
	tool := "#!/bin/sh\ncase \"$*\" in *--file=-*) while [ ! -e '" + resumed + "' ]; do sleep 0.05; done;; esac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "pg_restore"), []byte(tool), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() {
		if err := os.WriteFile(resumed, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
}

// The sill command writes to the database directly, so the fence does not stop
// it.
func TestAccessTakenAwayWhileTheRestoreStartsStaysAway(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db, users := site{t, pool}, auth.NewStore(pool)
	admin, demoted, unenrolled := db.user("administrator"), db.user("administrator"), db.user("editor")
	db.setTwoStep(unenrolled, "removed")
	appToken := "access-" + demoted.String()
	hash := auth.HashToken(appToken)
	db.exec(`INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'App', '{}') ON CONFLICT DO NOTHING`, appClient)
	db.exec(`INSERT INTO oauth_access_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
		VALUES ($1, $2, $2, $3, '{}', now() + interval '1 hour')`, hash[:], demoted, appClient)
	backupID := backUp(t, s, pool)
	run := uuid.New()
	db.exec(`INSERT INTO restore_drills (id, kind, backup_id, created_by) VALUES ($1, 'restore', $2, $3)`, run, backupID, admin)

	resume := holdPgRestore(t)
	restored := make(chan error, 1)
	go func() { restored <- workRun(t.Context(), s, run) }()
	waitUntil := func(what string, happened func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !happened(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				resume()
				t.Fatalf("waited too long for %s", what)
			}
		}
	}
	sessions := func(where string) (n int) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND `+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitUntil("the restore to copy the accounts", func() bool {
		return sessions(`application_name LIKE '`+restoreSession+`%' AND state = 'idle in transaction'
			AND state_change < clock_timestamp() - interval '500 milliseconds'`) == 1
	})
	var returned atomic.Int32
	changed := make(chan error, 3)
	for _, change := range []func() error{
		func() error { _, err := users.UpdateUserRole(t.Context(), demoted, auth.RoleEditor); return err },
		func() error { return users.ResetTwoFactor(t.Context(), unenrolled) },
		// A signed-in request reads its token before the account. PostgreSQL looks
		// for a deadlock after a second, and then ends the one that asked last.
		func() error {
			_, err := pool.Exec(t.Context(), `SELECT 1 FROM api_tokens t JOIN users u ON u.id = t.user_id`)
			return err
		},
	} {
		go func() {
			err := change()
			returned.Add(1)
			changed <- err
		}()
	}
	waitUntil("the changes to finish or to wait for the restore", func() bool {
		return int(returned.Load())+sessions(`wait_event_type = 'Lock' AND query_start < clock_timestamp() - interval '1200 milliseconds'`) == 3
	})
	resume()
	if err := <-restored; err != nil {
		t.Fatalf("restore: %v", err)
	}
	for range 3 {
		if err := <-changed; err != nil {
			t.Errorf("a change or read made while the restore started: %v", err)
		}
	}
	if got := db.account(demoted); got != "editor" {
		t.Errorf("the account demoted while the restore started = %q, want editor", got)
	}
	if n := db.texts(`SELECT 'two-step' FROM user_totp WHERE user_id = $1`, unenrolled); len(n) != 0 {
		t.Error("two-step sign-in that was removed while the restore started is back")
	}
	if _, err := users.ResolveOAuthToken(t.Context(), appToken); err == nil {
		t.Error("the app token that ended with the higher role works again")
	}
}

// PostgreSQL puts the whole row in the detail of a failed constraint.
func TestRestoreErrorLeavesOutPasswordHashes(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db, logs := site{t, pool}, captureLogs(t)
	db.user("administrator")
	dropConstraint := func(ctx context.Context) error {
		_, err := pool.Exec(ctx, `ALTER TABLE users DROP CONSTRAINT IF EXISTS refuses_the_hash`)
		return err
	}
	t.Cleanup(func() {
		if err := dropConstraint(context.Background()); err != nil {
			t.Error(err)
		}
	})
	db.exec(`ALTER TABLE users ADD CONSTRAINT refuses_the_hash CHECK (password_hash <> 'secret hash')`)
	backupID := backUp(t, s, pool)
	if err := dropConstraint(t.Context()); err != nil {
		t.Fatal(err)
	}
	db.exec(`DELETE FROM users`)
	admin, run := db.user("administrator"), uuid.New()
	db.exec(`UPDATE users SET password_hash = 'secret hash' WHERE id = $1`, admin)
	db.exec(`INSERT INTO restore_drills (id, kind, backup_id, created_by) VALUES ($1, 'restore', $2, $3)`, run, backupID, admin)

	err := workRun(t.Context(), s, run)
	if err == nil || !strings.Contains(err.Error(), "refuses_the_hash") {
		t.Fatalf("restore: err = %v, want it to name the constraint that failed", err)
	}
	row := db.texts(`SELECT to_jsonb(r)::text FROM restore_drills r`)
	for where, text := range map[string]string{"job's error": err.Error(), "log": logs.String(), "run": strings.Join(row, " ")} {
		if strings.Contains(text, "secret hash") {
			t.Errorf("the %s holds the password hash:\n%s", where, text)
		}
	}
}

// PostgreSQL quotes the row it was loading in the error's context.
func TestErrorWhileATableLoadsLeavesOutTheRow(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db, logs := site{t, pool}, captureLogs(t)
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP TABLE IF EXISTS test_loaded, test_stop_loading; DROP FUNCTION IF EXISTS test_loads()`); err != nil {
			t.Error(err)
		}
	})
	db.exec(`CREATE FUNCTION test_loads() RETURNS boolean LANGUAGE plpgsql AS $$
		BEGIN
			IF current_database() LIKE 'cms_drill_%' OR to_regclass('public.test_stop_loading') IS NOT NULL THEN
				RAISE EXCEPTION 'loading stopped';
			END IF;
			RETURN true;
		END $$`)
	db.exec(`CREATE TABLE test_loaded (v text CHECK (public.test_loads()))`)
	db.exec(`INSERT INTO test_loaded VALUES ('secret row')`)
	admin := db.user("administrator")
	backupID := backUp(t, s, pool)
	db.exec(`CREATE TABLE test_stop_loading ()`)
	restore := uuid.New()
	db.exec(`INSERT INTO restore_drills (id, kind, backup_id, created_by) VALUES ($1, 'restore', $2, $3)`, restore, backupID, admin)
	for name, run := range map[string]uuid.UUID{"restore": restore, "drill": queueDrillRow(t, pool, backupID)} {
		err := workRun(t.Context(), s, run)
		if err == nil || !strings.Contains(err.Error(), "loading stopped") {
			t.Fatalf("%s: err = %v, want the error that stopped it", name, err)
		}
		if strings.Contains(err.Error()+logs.String(), "secret row") {
			t.Errorf("the %s's error or log holds the row it was loading:\n%v\n%s", name, err, logs)
		}
	}
}

func TestRestoreNeverLeavesTheSiteWithoutAnAdministrator(t *testing.T) {
	editor := auth.RoleEditor
	for _, tc := range []struct {
		name string
		// before sets the site up for the backup and since changes it afterwards.
		// since returns who starts the restore, who keeps the role and who else is
		// an administrator.
		before func(site) []uuid.UUID
		since  func(site, *auth.Store, []uuid.UUID) (starter uuid.UUID, kept, others []uuid.UUID)
	}{
		{"who was an editor in the backup", func(db site) []uuid.UUID {
			return []uuid.UUID{db.user("administrator"), db.user("editor")}
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			db.exec(`UPDATE users SET role = 'administrator', password_hash = 'new' WHERE id = $1`, ids[1])
			if _, err := users.DeactivateUser(db.Context(), ids[0]); err != nil {
				db.Fatal(err)
			}
			return ids[1], ids[1:], nil
		}},
		{"who is not in the backup and has another account's address", func(db site) []uuid.UUID {
			return []uuid.UUID{db.user("administrator")}
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			starter := db.user("administrator")
			db.exec(`UPDATE users SET password_hash = NULL, avatar_media_id = NULL WHERE id = $1`, starter)
			db.addPasskey(starter)
			db.addIdentity(starter)
			db.setTwoStep(starter, "secret")
			var email string
			if err := db.pool.QueryRow(db.Context(), `SELECT email FROM users WHERE id = $1`, ids[0]).Scan(&email); err != nil {
				db.Fatal(err)
			}
			if _, err := users.DeleteUser(db.Context(), ids[0]); err != nil {
				db.Fatal(err)
			}
			db.exec(`UPDATE users SET email = $2 WHERE id = $1`, starter, email)
			return starter, []uuid.UUID{starter}, nil
		}},
		{"other than one whose only passkey was cloned", func(db site) []uuid.UUID {
			cloned := db.user("administrator")
			db.exec(`UPDATE users SET password_hash = NULL WHERE id = $1`, cloned)
			db.addPasskey(cloned)
			return []uuid.UUID{cloned, db.user("editor")}
		}, func(db site, _ *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			db.exec(`UPDATE passkey_credentials SET clone_warning = true`)
			db.exec(`UPDATE users SET role = 'administrator' WHERE id = $1`, ids[1])
			return ids[1], ids[1:], ids[:1]
		}},
		{"other than one who cannot sign in", func(db site) []uuid.UUID {
			return []uuid.UUID{db.user("administrator"), db.user("editor"), db.user("editor")}
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			db.exec(`UPDATE users SET role = 'administrator' WHERE id = ANY($1)`, ids[1:])
			db.exec(`UPDATE users SET password_hash = NULL WHERE id = $1`, ids[1])
			if _, err := users.UpdateUser(db.Context(), ids[0], auth.UserChange{Role: &editor}); err != nil {
				db.Fatal(err)
			}
			return ids[0], ids[2:], nil
		}},
		{"other than one demoted while the restore waited", func(db site) []uuid.UUID {
			return []uuid.UUID{db.user("administrator"), db.user("editor")}
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			db.exec(`UPDATE users SET role = 'administrator' WHERE id = $1`, ids[1])
			if _, err := users.UpdateUser(db.Context(), ids[0], auth.UserChange{Role: &editor}); err != nil {
				db.Fatal(err)
			}
			return ids[0], ids[1:], nil
		}},
		{"who was deactivated in the backup", func(db site) []uuid.UUID {
			ids := []uuid.UUID{db.user("administrator"), db.user("administrator")}
			db.exec(`UPDATE users SET deactivated_at = now() WHERE id = $1`, ids[1])
			return ids
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			if _, err := users.ReactivateUser(db.Context(), ids[1]); err != nil {
				db.Fatal(err)
			}
			if _, err := users.DeactivateUser(db.Context(), ids[0]); err != nil {
				db.Fatal(err)
			}
			return ids[1], ids[1:], nil
		}},
		{"who started it and one with a password", func(db site) []uuid.UUID {
			linked, starter := db.user("administrator"), db.user("editor")
			db.onlyLink(linked)
			db.onlyLink(starter)
			return []uuid.UUID{linked, starter, db.user("editor")}
		}, func(db site, _ *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			db.exec(`UPDATE users SET role = 'administrator' WHERE id = ANY($1)`, ids[1:])
			return ids[1], ids[1:], ids[:1]
		}},
		{"who started it where nobody has a password", func(db site) []uuid.UUID {
			linked, older, starter := db.user("administrator"), db.user("editor"), db.user("editor")
			for _, id := range []uuid.UUID{linked, older, starter} {
				db.onlyLink(id)
			}
			return []uuid.UUID{linked, older, starter}
		}, func(db site, _ *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			db.exec(`UPDATE users SET role = 'administrator' WHERE id = ANY($1)`, ids[1:])
			return ids[2], ids[2:], ids[:1]
		}},
		{"with a link before one with nothing", func(db site) []uuid.UUID {
			nothing, linked := db.user("editor"), db.user("editor")
			db.onlyLink(linked)
			return []uuid.UUID{db.user("administrator"), nothing, linked}
		}, func(db site, users *auth.Store, ids []uuid.UUID) (uuid.UUID, []uuid.UUID, []uuid.UUID) {
			db.exec(`UPDATE users SET role = 'administrator' WHERE id = ANY($1)`, ids[1:])
			db.exec(`UPDATE users SET password_hash = NULL WHERE id = $1`, ids[1])
			if _, err := users.UpdateUser(db.Context(), ids[0], auth.UserChange{Role: &editor}); err != nil {
				db.Fatal(err)
			}
			return ids[0], ids[2:], nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, pool, _ := newTestStore(t)
			db, logs := site{t, pool}, captureLogs(t)
			ids := tc.before(db)
			backupID := backUp(t, s, pool)
			starter, kept, others := tc.since(db, auth.NewStore(pool), ids)
			before := db.signIn(kept...)
			restoreAs(t, s, pool, starter, backupID)
			if got, want := db.texts(`SELECT id::text FROM users WHERE role = 'administrator' AND deactivated_at IS NULL`), sorted(slices.Concat(kept, others)...); !slices.Equal(got, want) {
				t.Errorf("active administrators = %v, want %v", got, want)
			}
			db.wantSignIn(before, kept...)
			if got, want := keptInLog(logs), sorted(kept...); !slices.Equal(got, want) {
				t.Errorf("the log names %v as kept, want %v", got, want)
			}
		})
	}
}

// Whether a passkey, a single sign-on link or an authenticator app works depends
// on settings that the database does not hold.
func TestOnlyAPasswordThatNeedsNoServerSettingCountsForAnAdministrator(t *testing.T) {
	for _, tc := range []struct {
		name   string
		signIn func(site, uuid.UUID)
		counts bool
	}{
		{"password", func(site, uuid.UUID) {}, true},
		{"password and two-step sign-in with a recovery code", func(db site, id uuid.UUID) { db.setTwoStep(id, "secret", "code") }, true},
		{"password and two-step sign-in without recovery codes", func(db site, id uuid.UUID) { db.setTwoStep(id, "secret") }, false},
		{"single sign-on link", site.onlyLink, false},
		{"passkey", func(db site, id uuid.UUID) {
			db.exec(`UPDATE users SET password_hash = NULL WHERE id = $1`, id)
			db.addPasskey(id)
		}, false},
		// Sign-in looks for the address in lower case.
		{"password with an address in capitals", func(db site, id uuid.UUID) {
			db.exec(`UPDATE users SET email = 'Admin@Example.test' WHERE id = $1`, id)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, pool, _ := newTestStore(t)
			db, logs := site{t, pool}, captureLogs(t)
			admin, promoted := db.user("administrator"), db.user("editor")
			tc.signIn(db, admin)
			backupID := backUp(t, s, pool)
			db.exec(`UPDATE users SET role = 'administrator' WHERE id = $1`, promoted)
			before := db.signIn(admin, promoted)
			restoreAs(t, s, pool, admin, backupID)

			role, kept := "administrator", sorted(promoted)
			if tc.counts {
				role, kept = "editor", nil
			}
			if got := db.account(promoted); got != role {
				t.Errorf("the administrator promoted since the backup = %q, want %q", got, role)
			}
			if got := db.account(admin); got != "administrator" {
				t.Errorf("the backup's administrator = %q", got)
			}
			if got := keptInLog(logs); !slices.Equal(got, kept) {
				t.Errorf("the log names %v as kept, want %v", got, kept)
			}
			db.wantSignIn(before, admin, promoted)
		})
	}
}

func TestRestoreFindsAFreeAddressForADeletedAccount(t *testing.T) {
	const address = "alice@example.test"
	for _, tc := range []struct {
		name string
		// inBackup is whether the address that starts with the deleted account's id
		// was already taken when the backup was made.
		inBackup bool
	}{{"its id's address is in the backup", true}, {"its id's address was taken since", false}} {
		t.Run(tc.name, func(t *testing.T) {
			s, pool, _ := newTestStore(t)
			db, users := site{t, pool}, auth.NewStore(pool)
			setEmail := func(id uuid.UUID, email string) {
				t.Helper()
				db.exec(`UPDATE users SET email = $2 WHERE id = $1`, id, email)
			}
			admin, deleted, heir, taker := db.user("administrator"), db.user("editor"), db.user("editor"), db.user("editor")
			disabled, capital, small := db.user("editor"), db.user("editor"), db.user("editor")
			setEmail(deleted, address)
			setEmail(disabled, "disabled@example.test")
			setEmail(capital, "Case@Example.test")
			setEmail(small, "case@example.test")
			if tc.inBackup {
				setEmail(taker, deleted.String()+"."+address)
			}
			backupID := backUp(t, s, pool)

			if _, err := users.DeleteUser(t.Context(), deleted); err != nil {
				t.Fatal(err)
			}
			if _, err := users.DeactivateUser(t.Context(), disabled); err != nil {
				t.Fatal(err)
			}
			setEmail(heir, address)
			if !tc.inBackup {
				setEmail(taker, deleted.String()+"."+address)
			}
			// Three accounts, one of them deactivated, pass their addresses on in a circle.
			setEmail(capital, "moving@example.test")
			setEmail(small, "Case@Example.test")
			setEmail(disabled, "case@example.test")
			setEmail(capital, "disabled@example.test")
			accounts := []uuid.UUID{admin, heir, taker, disabled, capital, small}
			before := db.signIn(accounts...)
			restoreAs(t, s, pool, admin, backupID)

			db.wantSignIn(before, accounts...)
			if got := db.texts(`SELECT email FROM users WHERE id = $1`, deleted); len(got) != 1 || got[0] == address || !strings.HasSuffix(got[0], "."+address) {
				t.Errorf("address of the deleted account = %v, want it to end in .%s", got, address)
			}
			if got := db.account(deleted); got != "editor, disabled" {
				t.Errorf("deleted account = %q, want it disabled", got)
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

// Nobody can take a write, a sign-in or a view-as session out of the records by
// restoring a backup from before it.
func TestRestoreKeepsTheRecordsOfWhoDidWhat(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	admin := db.user("administrator")
	records := func() []string {
		t.Helper()
		return db.texts(`SELECT (to_jsonb(a) - 'user_id' - 'impersonator_id')::text FROM audit_log a
			UNION ALL SELECT (to_jsonb(h) - 'user_id')::text FROM login_history h
			UNION ALL SELECT (to_jsonb(i) - 'session_id' - 'ended_at' - 'end_cause')::text FROM impersonations i
			UNION ALL SELECT to_jsonb(a)::text FROM sign_in_alerts a WHERE user_id = $1 ORDER BY 1`, admin)
	}
	add := func(who uuid.UUID, name string) {
		t.Helper()
		db.exec(`INSERT INTO audit_log (user_id, impersonator_id, impersonated, via, action, object_kind, object_name) VALUES ($1, $1, true, 'admin', 'entries.publish', 'entry', $2)`, who, name)
		db.exec(`INSERT INTO login_history (id, user_id, email, success, method, provider_key, provider_name) VALUES (gen_random_uuid(), $1, $2, true, 'oidc', 'team', 'Team IdP')`, who, name)
		db.exec(`WITH s AS (INSERT INTO admin_sessions (id, token_hash, user_id, expires_at)
				VALUES (gen_random_uuid(), sha256($2::text::bytea), $1, now() + interval '1 day') RETURNING id)
			INSERT INTO impersonations (id, administrator_id, administrator_name, target_id, target_name, reason, session_id)
			SELECT gen_random_uuid(), $1, $2, $1, $2, 'help', id FROM s`, who, name)
		db.exec(`INSERT INTO sign_in_alerts (id, user_id, first_failed_at, last_failed_at) VALUES (gen_random_uuid(), $1, now(), now())`, who)
	}
	add(admin, "expired since")
	backupID := backUp(t, s, pool)
	db.exec(`DELETE FROM audit_log`)
	db.exec(`DELETE FROM login_history`)
	db.exec(`DELETE FROM impersonations`)
	db.exec(`DELETE FROM sign_in_alerts`)
	later := db.user("editor")
	add(admin, "by the administrator")
	add(later, "by somebody the backup does not have")
	long := db.user("author")
	add(long, "left open")
	db.exec(`UPDATE impersonations SET started_at = now() - interval '1 day' WHERE administrator_id = $1`, long)
	before := records()
	if len(before) != 10 {
		t.Fatalf("before the restore: %v, want 10 records", before)
	}
	var restoredFrom time.Time
	if err := pool.QueryRow(t.Context(), `SELECT clock_timestamp()`).Scan(&restoredFrom); err != nil {
		t.Fatal(err)
	}
	restoreAs(t, s, pool, admin, backupID)
	if after := records(); !slices.Equal(after, before) {
		t.Errorf("records after the restore = %v, want the ones from just before it, %v", after, before)
	}
	want := []string{
		"left open: nobody", "left open: nobody by nobody",
		"by somebody the backup does not have: nobody", "by somebody the backup does not have: nobody by nobody",
		fmt.Sprintf("by the administrator: %s", admin), fmt.Sprintf("by the administrator: %s by %s", admin, admin),
	}
	slices.Sort(want)
	got := db.texts(`SELECT format('%s: %s by %s', object_name, coalesce(user_id::text, 'nobody'), coalesce(impersonator_id::text, 'nobody')) FROM audit_log
		UNION ALL SELECT format('%s: %s', email, coalesce(user_id::text, 'nobody')) FROM login_history`)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("people of the records = %q, want %q", got, want)
	}
	if got := db.texts(`SELECT provider_key || '/' || provider_name FROM login_history WHERE method = 'oidc' ORDER BY email`); !slices.Equal(got, []string{"team/Team IdP", "team/Team IdP", "team/Team IdP"}) {
		t.Errorf("login providers after the restore = %q, want three team/Team IdP rows", got)
	}
	if got := db.texts(`SELECT user_id::text FROM sign_in_alerts`); !slices.Equal(got, []string{admin.String()}) {
		t.Errorf("alerts after the restore are for %v, want one for %s", got, admin)
	}
	wantViews := []string{"by somebody the backup does not have: sign_out", "by the administrator: sign_out", "left open: timeout"}
	if got := db.texts(`SELECT administrator_name || ': ' || end_cause FROM impersonations
		WHERE session_id IS NULL AND CASE end_cause WHEN 'timeout' THEN ended_at = started_at + make_interval(secs => $1)
			ELSE ended_at BETWEEN $2 AND clock_timestamp() END ORDER BY 1`, auth.ImpersonationLimit.Seconds(), restoredFrom); !slices.Equal(got, wantViews) {
		t.Errorf("ended view-as sessions = %q, want %q", got, wantViews)
	}
}

func TestRestoreKeepsAGitHubIdentityWithItsUsername(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	admin := db.user("administrator")
	linked := db.user("editor")
	db.exec(`INSERT INTO user_identities (id, user_id, issuer, subject, email, username)
		VALUES (gen_random_uuid(), $1, 'https://github.com', '12345', '', 'octocat')`, linked)
	backupID := backUp(t, s, pool)

	db.exec(`UPDATE user_identities SET subject = '67890', username = 'renamed' WHERE user_id = $1`, linked)
	restoreAs(t, s, pool, admin, backupID)

	var subject, email, username string
	if err := pool.QueryRow(t.Context(), `SELECT subject, email, username FROM user_identities
		WHERE user_id = $1 AND issuer = 'https://github.com'`, linked).Scan(&subject, &email, &username); err != nil {
		t.Fatal(err)
	}
	if subject != "67890" || email != "" || username != "renamed" {
		t.Errorf("restored GitHub identity = subject %q, email %q, username %q; want the identity just before the restore", subject, email, username)
	}
}

func TestRestoreKeepsTheNetworkAccessRule(t *testing.T) {
	s, pool, _ := newTestStore(t)
	db := site{t, pool}
	admin := db.user("administrator")
	db.exec(`INSERT INTO network_access (mode, networks, gateway) VALUES ('watch', '[{"id":"office","name":"Office","range":"192.0.2.0/24","use":"all"}]', '{"mode":"watch","provider":"cloudflare_access","team_domain":"team.cloudflareaccess.com","audience":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}')`)
	db.exec(`INSERT INTO network_access_attempts (address, kind, subject, day, count, blocked_count, last_at) VALUES ('198.51.100.7', 'admin', 'old', '2027-01-01', 1, 1, now())`)
	backupID := backUp(t, s, pool)
	db.exec(`UPDATE network_access SET mode = 'on', networks = '[{"id":"tokens","name":"Tokens","range":"2001:db8::/32","use":"tokens"}]', gateway = '{"mode":"on","provider":"google_iap","audience":"/projects/123/apps/456"}'`)
	db.exec(`DELETE FROM network_access_attempts`)
	db.exec(`INSERT INTO network_access_attempts (address, kind, subject, day, count, blocked_count, last_at) VALUES ('198.51.100.8', 'token', 'new', '2027-01-02', 2, 2, now())`)
	rule := func() []string {
		t.Helper()
		return db.texts(`SELECT mode || networks::text || gateway::text FROM network_access UNION ALL SELECT address || kind || subject || day || count FROM network_access_attempts`)
	}
	before := rule()
	restoreAs(t, s, pool, admin, backupID)
	if after := rule(); !slices.Equal(after, before) {
		t.Errorf("network access after the restore = %v, want what was there just before it, %v", after, before)
	}
}

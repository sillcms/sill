package backups

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func requireTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pg_dump", "pg_restore", "psql"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
}

// listsMarker reports whether a dump's table of contents names the trash
// restore marker.
func listsMarker(t *testing.T, dump string) bool {
	t.Helper()
	toc, err := runTool(t.Context(), os.Environ(), "pg_restore", "--list", dump)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(toc, content.RestoreMarkerTable)
}

// A restore with --clean drops and recreates every table in the dump, so a
// dump holding the marker table would wipe the marker a restore just wrote.
func TestBackupDumpLeavesOutRestoreMarker(t *testing.T) {
	requireTools(t)
	s, pool, _ := newTestStore(t)
	if err := content.MarkRestore(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	key, _, _, counts, err := s.dump(t.Context(), uuid.New())
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	if _, ok := counts["public."+content.RestoreMarkerTable]; ok {
		t.Error("table counts include the marker, so a drill would report it missing")
	}
	r, err := s.driver.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	path := filepath.Join(t.TempDir(), "site.dump")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(f, r); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if listsMarker(t, path) {
		t.Error("the backup dump contains the trash restore marker table")
	}
}

func TestBackupScriptLeavesOutRestoreMarker(t *testing.T) {
	requireTools(t)
	pool := testdb.Open(t)
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "../../../scripts/backup.sh", dir)
	cmd.Env = append(os.Environ(), "DATABASE_URL="+pool.Config().ConnString(), "MEDIA_DRIVER=s3")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("backup.sh: %v\n%s", err, out)
	}
	dumps, err := filepath.Glob(filepath.Join(dir, "*.dump"))
	if err != nil || len(dumps) != 1 {
		t.Fatalf("dumps = %v, %v", dumps, err)
	}
	if listsMarker(t, dumps[0]) {
		t.Error("the backup script's dump contains the trash restore marker table")
	}
}

// The script must write the marker before pg_restore replaces entries, so a
// purge on the server cannot delete restored trash on the backup's clock, and
// clear it with the clock reset once the restore is in.
func TestRestoreScriptMarksTheRestoreAndRestartsTheTrashClock(t *testing.T) {
	requireTools(t)
	pool := testdb.Open(t)
	ctx := t.Context()
	trashed, draft := uuid.New(), uuid.New()
	for id, status := range map[uuid.UUID]string{trashed: "trash", draft: "draft"} {
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
			VALUES ($1, 'post', $2, 'en', $1, $3, 'Restored')`, id, "restored-"+status, status); err != nil {
			t.Fatalf("insert %s: %v", status, err)
		}
	}
	testdb.BackdateTrash(t, pool, trashed, 45)
	dump := filepath.Join(t.TempDir(), "site.dump")
	if _, err := runTool(ctx, pgEnv(pool, pool.Config().ConnConfig.Database), "pg_dump", "--no-password", "--format=custom",
		"--exclude-table="+content.RestoreMarkerTable, "--file="+dump); err != nil {
		t.Fatalf("pg_dump: %v", err)
	}

	// A pg_restore in front of the real one records whether the marker is
	// there when the restore starts.
	realRestore, err := exec.LookPath("pg_restore")
	if err != nil {
		t.Fatal(err)
	}
	bin, seen := t.TempDir(), filepath.Join(t.TempDir(), "marker")
	shim := "#!/usr/bin/env bash\nset -e\npsql -w --no-psqlrc -Atc 'SELECT count(*) FROM " + content.RestoreMarkerTable +
		"' >" + seen + "\nexec " + realRestore + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "pg_restore"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "../../../scripts/restore.sh", "--force", dump)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"),
		"RESTORE_DATABASE_URL="+pool.Config().ConnString(), "DATABASE_URL=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restore.sh: %v\n%s", err, out)
	}

	if got, err := os.ReadFile(seen); err != nil || strings.TrimSpace(string(got)) != "1" {
		t.Errorf("marker rows when pg_restore started = %q (%v), want 1", got, err)
	}
	var trashedAt, draftAt *time.Time
	var markers int
	if err := pool.QueryRow(ctx, `SELECT (SELECT trashed_at FROM entries WHERE id = $1), (SELECT trashed_at FROM entries WHERE id = $2),
		(SELECT count(*) FROM trash_restore_marker)`, trashed, draft).Scan(&trashedAt, &draftAt, &markers); err != nil {
		t.Fatal(err)
	}
	if trashedAt == nil || time.Since(*trashedAt) > time.Minute {
		t.Errorf("restored trash trashed_at = %v, want about now", trashedAt)
	}
	if draftAt != nil {
		t.Errorf("draft trashed_at = %v, want NULL", draftAt)
	}
	if markers != 0 {
		t.Errorf("marker rows after the restore = %d, want 0", markers)
	}
}

// A failed pg_restore does not prove the restore rolled back, so the script
// leaves the marker. The next purge then restarts the trash clock and clears
// the marker instead of deleting the trash.
func TestFailedRestoreScriptLeavesTheMarkerForThePurge(t *testing.T) {
	requireTools(t)
	pool := testdb.Open(t)
	ctx := t.Context()
	trashed := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
		VALUES ($1, 'post', 'failed-restore', 'en', $1, 'trash', 'Restored')`, trashed); err != nil {
		t.Fatal(err)
	}
	testdb.BackdateTrash(t, pool, trashed, 45)

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pg_restore"), []byte("#!/usr/bin/env bash\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	dump := filepath.Join(t.TempDir(), "site.dump")
	if err := os.WriteFile(dump, []byte("not a dump"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "../../../scripts/restore.sh", "--force", dump)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"),
		"RESTORE_DATABASE_URL="+pool.Config().ConnString(), "DATABASE_URL=")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("restore.sh succeeded with a failing pg_restore\n%s", out)
	}
	var markers int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM trash_restore_marker`).Scan(&markers); err != nil || markers != 1 {
		t.Fatalf("marker rows after the failed restore = %d (%v), want 1", markers, err)
	}

	if err := content.NewStore(pool, &testdb.Notifier{}).PurgeTrash(ctx); err != nil {
		t.Fatalf("purge: %v", err)
	}
	var trashedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT (SELECT trashed_at FROM entries WHERE id = $1),
		(SELECT count(*) FROM trash_restore_marker)`, trashed).Scan(&trashedAt, &markers); err != nil {
		t.Fatal(err)
	}
	if trashedAt == nil || time.Since(*trashedAt) > time.Minute {
		t.Errorf("trash trashed_at after the purge = %v, want about now (entry kept, clock reset)", trashedAt)
	}
	if markers != 0 {
		t.Errorf("marker rows after the purge = %d, want 0", markers)
	}
}

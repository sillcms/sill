package backups

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func fakeFailingRestoreTool(t *testing.T) (metaPath, copyPath string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	metaPath = filepath.Join(dir, "pg-restore.meta")
	copyPath = filepath.Join(dir, "restore.list")
	tool := `#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "--list" ]]; then
  cat <<'TOC'
;
; Selected TOC Entries:
;
100; 1259 1 TABLE public entries cms
101; 0 1 TABLE DATA public entries cms
102; 1259 2 TABLE public trash_restore_marker cms
103; 0 2 TABLE DATA public trash_restore_marker cms
104; 2606 3 CONSTRAINT public trash_restore_marker trash_restore_marker_pkey cms
TOC
  exit 0
fi
last=""
for a in "$@"; do
  case "$a" in
    --use-list=*)
      list_path="${a#--use-list=}"
      printf 'list=%s\n' "$list_path" >> "$RESTORE_TEST_META"
      cp "$list_path" "$RESTORE_TEST_COPY"
      ;;
  esac
  last="$a"
done
printf 'dump=%s\n' "$last" >> "$RESTORE_TEST_META"
echo 'pg_restore: forced failure' >&2
exit 1
`
	path := filepath.Join(bin, "pg_restore")
	if err := os.WriteFile(path, []byte(tool), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RESTORE_TEST_META", metaPath)
	t.Setenv("RESTORE_TEST_COPY", copyPath)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return metaPath, copyPath
}

func TestFailedRestoreUsesTempListAndDoesNotClaimUnchanged(t *testing.T) {
	requireTools(t)
	s, pool, _ := newTestStore(t)
	ctx := t.Context()
	if problem := ToolsProblem(ctx, pool); problem != "" {
		t.Skip(problem)
	}
	lock, err := s.lockOps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()

	var versions []int64
	if err := pool.QueryRow(ctx, appliedMigrationsSQL).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	backupID := uuid.New()
	key := "backups/" + backupID.String() + ".dump"
	payload := []byte("not a real dump; pg_restore is faked")
	if err := s.driver.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO backups (id, kind, status, progress, size_bytes, file_key, schema_versions, finished_at, expires_at)
		VALUES ($1, 'manual', 'succeeded', 100, $2, $3, $4, now(), now() + interval '1 day')`,
		backupID, len(payload), key, versions); err != nil {
		t.Fatal(err)
	}
	runID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO restore_drills (id, kind, backup_id, status)
		VALUES ($1, 'restore', $2, 'running')`, runID, backupID); err != nil {
		t.Fatal(err)
	}

	metaPath, copyPath := fakeFailingRestoreTool(t)
	err = s.restore(ctx, lock, runID, backupID, true)
	if err == nil {
		t.Fatal("restore succeeded although pg_restore failed")
	}
	reason := reasonFor(err, "restore failed")
	if !strings.Contains(reason, "the restore failed") {
		t.Fatalf("restore error = %v; restore failure reason = %q, want the failure named", err, reason)
	}
	if strings.Contains(reason, "unchanged") {
		t.Fatalf("restore failure reason = %q, must not claim the site is unchanged", reason)
	}

	meta, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("pg_restore did not run: %v", err)
	}
	values := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(meta)), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[key] = value
		}
	}
	listPath := values["list"]
	dumpPath := values["dump"]
	if listPath == "" || dumpPath == "" {
		t.Fatalf("pg_restore metadata %q, want list and dump paths", meta)
	}
	if listPath == dumpPath+".list" {
		t.Fatalf("restore list uses the fixed path %q", listPath)
	}
	base := filepath.Base(listPath)
	if !strings.HasPrefix(base, "restore-") || !strings.HasSuffix(base, ".list") {
		t.Fatalf("restore list file %q does not use the restore-*.list temp pattern", base)
	}
	list, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatalf("pg_restore did not receive a readable list: %v", err)
	}
	if !strings.Contains(string(list), "TABLE public entries") {
		t.Errorf("restore list does not keep entries:\n%s", list)
	}
	if strings.Contains(string(list), "trash_restore_marker") {
		t.Errorf("restore list contains the trash restore marker:\n%s", list)
	}
}

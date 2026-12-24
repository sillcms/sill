package sitecache

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/backups"
	"gocms/api/internal/deploy"
	"gocms/api/internal/settings"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

// purgeAtLatest applies a purge of tags the way a publish broadcast does.
func (n *publicAPINode) purgeAtLatest(pool *pgxpool.Pool, tags ...string) {
	n.t.Helper()
	generation, err := deploy.LatestPurgeGeneration(n.t.Context(), pool)
	if err != nil {
		n.t.Fatal(err)
	}
	applier, _ := n.listener.generationApplier()
	if err := n.listener.purgeDurableWithRetry(n.t.Context(), applier, PublishTags(tags), generation); err != nil {
		n.t.Fatal(err)
	}
}

func (n *publicAPINode) mustCache(when string) {
	n.t.Helper()
	n.get()
	if !n.get() {
		n.t.Fatalf("%s: a new response is not served from the cache", when)
	}
}

func TestUnpublishAfterARestoreReachesTheSharedCache(t *testing.T) {
	pool := testdb.Open(t)
	if problem := backups.ToolsProblem(t.Context(), pool); problem != "" {
		t.Skip(problem)
	}
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := backups.NewStore(pool, jobs, driver, backups.Config{
		Retention: time.Hour, Media: driver,
		Maintenance: settings.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx)),
	})
	backupID, runID := uuid.New(), uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO backups (id, kind) VALUES ($1, 'manual')`, backupID); err != nil {
		t.Fatal(err)
	}
	row := &rivertype.JobRow{Attempt: 1, MaxAttempts: 1}
	if err := backups.NewBackupWorker(store).Work(t.Context(), &river.Job[backups.BackupArgs]{JobRow: row, Args: backups.BackupArgs{BackupID: backupID}}); err != nil {
		t.Fatalf("backup: %v", err)
	}

	// Publishes after the backup leave Redis ahead of the backup's generation.
	for range 20 {
		recordPurgedTags(t, pool, "entry:1")
	}
	node := startPublicAPINode(t, pool, newFakeRedis())
	node.mustCache("before the restore")

	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, backup_id) VALUES ($1, 'restore', $2)`, runID, backupID); err != nil {
		t.Fatal(err)
	}
	if err := backups.NewRunWorker(store).Work(t.Context(), &river.Job[backups.RunArgs]{JobRow: row, Args: backups.RunArgs{RunID: runID, Force: true}}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	node.purgeAtLatest(pool, "site")
	if node.get() {
		t.Error("response from before the restore is still served from the cache")
	}

	node.mustCache("after the restore")
	recordPurgedTags(t, pool, "entry:1")
	node.purgeAtLatest(pool, "entry:1")
	if node.get() {
		t.Error("response from before the unpublish is still served from the cache")
	}
}

// scripts/restore.sh replaces the whole database while the API is stopped, so
// the server that starts afterwards finds Redis ahead of PostgreSQL.
func TestServerStartedOnAnOlderDatabaseCatchesUpWithTheSharedCache(t *testing.T) {
	pool := testdb.Open(t)
	server := newFakeRedis()
	for range 20 {
		recordPurgedTags(t, pool, "entry:1")
	}
	startPublicAPINode(t, pool, server).mustCache("before the restore")

	execPurgeSQL(t, pool, `UPDATE purge_generation_state SET generation = 5`)
	execPurgeSQL(t, pool, `UPDATE purge_generations SET generation = 5`)
	node := startPublicAPINode(t, pool, server)
	if node.get() {
		t.Error("response from the replaced database is still served from the cache")
	}
	node.mustCache("after the start")
	recordPurgedTags(t, pool, "entry:1")
	node.purgeAtLatest(pool, "entry:1")
	if node.get() {
		t.Error("response from before the unpublish is still served from the cache")
	}
}

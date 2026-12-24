package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/config"
	"gocms/api/internal/importer"
	"gocms/api/internal/logging"
	"gocms/api/internal/storage"
)

// wordpressScanCommand snapshots a WordPress MySQL database into a scan run.
// The connection string is read from the environment only: as an argument it
// would be visible in the process list, and nothing it carries may reach a
// log line, a run row or an error an API caller can see. Scanning and
// importing then run as the same server jobs a WXR upload uses.
func wordpressScanCommand(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill wordpress scan", "usage: sill wordpress scan [--table-prefix wp_]\n\nReads the MySQL DSN from WORDPRESS_DATABASE_URL, in the go-sql-driver form:\n  user:password@tcp(host:3306)/database", stderr)
	prefix := flags.String("table-prefix", "wp_", "WordPress table prefix")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return errUsage
	}
	dsn := logging.Secret(os.Getenv("WORDPRESS_DATABASE_URL"))
	if dsn == "" {
		return errors.New("WORDPRESS_DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	pool, store, err := openImportStore(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	snapshot, err := importer.SnapshotWordPressDatabase(ctx, dsn, *prefix)
	if err != nil {
		return fmt.Errorf("scan wordpress database: %w", err)
	}
	run, err := store.CreateDatabaseScan(ctx, uuid.Nil, snapshot)
	if err != nil {
		return fmt.Errorf("create scan: %w", err)
	}
	if err := writef(stdout, "scan run %s queued; the server scans the snapshot as a background job\n", run.ID); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return waitWordPressScan(ctx, store, run.ID, stdout)
}

func waitWordPressScan(ctx context.Context, store *importer.Store, id uuid.UUID, stdout io.Writer) error {
	for {
		run, err := store.Get(ctx, id)
		if err != nil {
			return fmt.Errorf("read scan run: %w", err)
		}
		switch run.Status {
		case "scanned":
			if run.Report == nil {
				return writef(stdout, "scan finished\n")
			}
			return writef(stdout, "scan finished: %d posts, %d pages, %d media, %d categories, %d tags, %d authors, %d menus, %d comments left behind\n",
				run.Report.Posts, run.Report.Pages, run.Report.Media, run.Report.Categories, run.Report.Tags, run.Report.Authors, run.Report.Menus, run.Report.Comments)
		case "failed":
			return fmt.Errorf("scan failed: %s", run.Error)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("scan is still running; check run %s in the admin or retry later", id)
		case <-time.After(2 * time.Second):
		}
	}
}

func wordpressImportCommand(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill wordpress import", "usage: sill wordpress import [--create-accounts] <scan-run-id>", stderr)
	createAccounts := flags.Bool("create-accounts", false, "create accounts for authors the import has no user for")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return errUsage
	}
	scanID, err := uuid.Parse(flags.Arg(0))
	if err != nil {
		return fmt.Errorf("scan run id: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	pool, store, err := openImportStore(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	run, err := store.StartImport(ctx, uuid.Nil, scanID, *createAccounts)
	if err != nil {
		return fmt.Errorf("start import: %w", err)
	}
	if err := writef(stdout, "import run %s queued; the server imports as a background job\n", run.ID); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	for {
		run, err := store.Get(ctx, run.ID)
		if err != nil {
			return fmt.Errorf("read import run: %w", err)
		}
		switch run.Status {
		case "succeeded":
			rep := run.ImportReport
			if rep == nil {
				return writef(stdout, "import finished\n")
			}
			return writef(stdout, "import finished: %d entries, %d media, %d terms, %d menus, %d redirects; %d objects skipped\n",
				rep.EntriesCreated, rep.MediaCreated, rep.TermsCreated, rep.MenusCreated, rep.RedirectsCreated, rep.ObjectsSkipped)
		case "failed":
			return fmt.Errorf("import failed: %s", run.Error)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("import is still running; check run %s in the admin or retry later", run.ID)
		case <-time.After(2 * time.Second):
		}
	}
}

// openImportStore builds the pieces a WordPress scan shares with the server:
// the PostgreSQL pool the run rows and jobs live in, and the export object
// storage the snapshot artifact is written to.
func openImportStore(ctx context.Context) (*pgxpool.Pool, *importer.Store, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("config: %w", err)
	}
	if err := cfg.CheckExportDir(importer.KeyPrefix); err != nil {
		return nil, nil, fmt.Errorf("export storage: %w", err)
	}
	pool, err := openPool(ctx)
	if err != nil {
		return nil, nil, err
	}
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("river: %w", err)
	}
	driver, err := storage.NewLocal(cfg.ExportDir)
	if err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("export storage: %w", err)
	}
	return pool, importer.NewStore(pool, jobs, driver), nil
}

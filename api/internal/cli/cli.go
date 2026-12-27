// Package cli implements the sill operations CLI.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/config"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/webhooks"
)

var (
	errUsage = errors.New("usage")
	errHelp  = errors.New("help")
)

// Run runs one CLI command and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printMainUsage(stderr)
		return 2
	}

	var err error
	switch args[0] {
	case "user":
		if len(args) < 2 {
			printMainUsage(stderr)
			return 2
		}
		switch args[1] {
		case "create":
			err = createUser(args[2:], stdout, stderr)
		case "reset-link":
			err = resetLink(args[2:], stdout, stderr)
		case "reset-two-factor":
			err = resetTwoFactor(args[2:], stdout, stderr)
		case "set-role":
			err = setUserRole(args[2:], stdout, stderr)
		default:
			printMainUsage(stderr)
			return 2
		}
	case "users":
		switch {
		case len(args) >= 2 && args[1] == "list":
			err = listUsers(args[2:], stdout, stderr)
		case len(args) >= 2 && args[1] == "import":
			err = importUsersCommand(args[2:], stdout, stderr)
		default:
			printMainUsage(stderr)
			return 2
		}
	case "entries":
		if len(args) < 2 {
			printMainUsage(stderr)
			return 2
		}
		switch args[1] {
		case "list":
			err = listEntries(args[2:], stdout, stderr)
		case "export":
			err = exportEntries(args[2:], stdout, stderr)
		case "import":
			err = importEntriesCommand(args[2:], stdout, stderr)
		default:
			printMainUsage(stderr)
			return 2
		}
	case "model":
		if len(args) < 2 {
			printMainUsage(stderr)
			return 2
		}
		switch args[1] {
		case "lock":
			err = lockModel(args[2:], stdout, stderr)
		case "check":
			err = checkModel(args[2:], stdout, stderr)
		case "orphans":
			err = listOrphans(args[2:], stdout, stderr)
		case "prune":
			err = pruneOrphans(args[2:], stdout, stderr)
		default:
			printMainUsage(stderr)
			return 2
		}
	case "wordpress":
		if len(args) < 2 {
			printMainUsage(stderr)
			return 2
		}
		switch args[1] {
		case "scan":
			err = wordpressScanCommand(args[2:], stdout, stderr)
		case "import":
			err = wordpressImportCommand(args[2:], stdout, stderr)
		default:
			printMainUsage(stderr)
			return 2
		}
	default:
		printMainUsage(stderr)
		return 2
	}

	if errors.Is(err, errHelp) {
		return 0
	}
	if errors.Is(err, errUsage) {
		return 2
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "sill: %v\n", err)
		return 1
	}
	return 0
}

func printMainUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `usage: sill <command> [arguments]

Commands:
  user create --email <email> --name <name> --role <administrator|editor|author|contributor|key of a custom role>
  user reset-link [--admin-url <url>] <email>
  user reset-two-factor <email>
  users list
  users import <wp-users.json>
  user set-role <email> <role>
  entries list [--type <type>] [--lang <code>] [--status <status>] [--limit <n>]
  entries export [--lang <code>]
  entries import [--dry-run] <file.jsonl>
  entries import [--dry-run] --bundle <directory-or-zip>
  model lock [--file <model.lock.json>]
  model check [--file <model.lock.json>]
  model orphans
  model prune [--yes]
  wordpress scan [--table-prefix wp_]
  wordpress import [--create-accounts] <scan-run-id>`)
}

func newFlagSet(name, usage string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, usage)
	}
	return flags
}

func writef(w io.Writer, format string, args ...any) error {
	_, err := fmt.Fprintf(w, format, args...)
	return err
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return errHelp
		}
		flags.Usage()
		return errUsage
	}
	return nil
}

func openPool(ctx context.Context) (*pgxpool.Pool, error) {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	pool, err := db.Open(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return pool, nil
}

func openContentStore(ctx context.Context) (*pgxpool.Pool, *content.Store, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("config: %w", err)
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
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 30 * time.Second})
	store := content.NewStore(pool, notifier).WithEntryEvents(webhooks.NewNotifier(jobs, cfg.SiteURL))
	return pool, store, nil
}

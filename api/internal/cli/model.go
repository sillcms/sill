package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
)

// lockFile is the committed snapshot, from the api directory.
const lockFile = "internal/model/model.lock.json"

func lockModel(args []string, stdout, stderr io.Writer) error {
	path, err := lockPath("lock", args, stderr)
	if err != nil {
		return err
	}
	if err := writeLock(content.DeclaredModel(), path, stdout); err != nil {
		return err
	}
	return writeFieldAccessors(content.DeclaredModel(), path, stdout)
}

// writeFieldAccessors updates the site's typed custom fields, web/ being beside
// the api directory the lock is in. A lock written elsewhere has no site.
func writeFieldAccessors(m *model.Model, lock string, stdout io.Writer) error {
	path := filepath.Join(filepath.Dir(lock), "..", "..", "..", "web", "src", "lib", "declared-fields.ts")
	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		return nil
	}
	if err := os.WriteFile(path, m.FieldAccessors(), 0o644); err != nil { //nolint:gosec // A source file, committed and readable like the rest.
		return fmt.Errorf("write the site's field accessors: %w", err)
	}
	return writef(stdout, "wrote %s\n", path)
}

func checkModel(args []string, stdout, stderr io.Writer) error {
	path, err := lockPath("check", args, stderr)
	if err != nil {
		return err
	}
	return checkLock(content.DeclaredModel(), path, stdout, stderr)
}

// lockPath reads --file, or finds the lock from the repository root or its api
// directory.
func lockPath(command string, args []string, stderr io.Writer) (string, error) {
	flags := newFlagSet("sill model "+command, "usage: sill model "+command+" [--file <model.lock.json>]", stderr)
	path := flags.String("file", "", "the lock file; found by itself in a checkout")
	if err := parseNoArgs(flags, args); err != nil {
		return "", err
	}
	if *path != "" {
		return *path, nil
	}
	for _, candidate := range []string{lockFile, filepath.Join("api", lockFile)} {
		if info, err := os.Stat(filepath.Dir(candidate)); err == nil && info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("run this in a checkout of the site's code, or pass --file")
}

func parseNoArgs(flags *flag.FlagSet, args []string) error {
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return errUsage
	}
	return nil
}

func writeLock(m *model.Model, path string, stdout io.Writer) error {
	raw, err := m.LockJSON()
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil { //nolint:gosec // A source file, committed and readable like the rest.
		return fmt.Errorf("write the model lock: %w", err)
	}
	return writef(stdout, "wrote %s\n", path)
}

func checkLock(m *model.Model, path string, stdout, stderr io.Writer) error {
	raw, err := os.ReadFile(path) //nolint:gosec // The operator names the file.
	if err != nil {
		return fmt.Errorf("read the model lock: %w", err)
	}
	lock, err := model.ParseLock(raw)
	if err != nil {
		return err
	}
	if breaks := m.Breaks(lock); len(breaks) > 0 {
		for _, line := range breaks {
			if err := writef(stderr, "%s\n", line); err != nil {
				return err
			}
		}
		return fmt.Errorf("the content model changed in ways that can hurt stored entries: %d listed above. If all are intended, run `sill model lock` and commit the lock with the change", len(breaks))
	}
	current, err := m.LockJSON()
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, current) {
		for _, line := range m.Changes(lock) {
			if err := writef(stdout, "%s\n", line); err != nil {
				return err
			}
		}
		return writef(stdout, "the content model is safe for stored entries, but the lock is out of date: run `sill model lock` and commit it\n")
	}
	return writef(stdout, "the content model matches its lock\n")
}

func listOrphans(args []string, stdout, stderr io.Writer) error {
	if err := parseNoArgs(newFlagSet("sill model orphans", "usage: sill model orphans", stderr), args); err != nil {
		return err
	}
	ctx := context.Background()
	pool, store, err := openContentStore(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	orphans, err := store.OrphanedFields(ctx)
	if err != nil {
		return err
	}
	return printOrphans(stdout, orphans)
}

func pruneOrphans(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill model prune", `usage: sill model prune [--yes]

Counts the custom field values the content model no longer declares. With --yes
it removes them for good from entries, their working drafts and releases.
Revisions keep theirs, and so does a key that a field names in Was.`, stderr)
	yes := flags.Bool("yes", false, "remove the values; without it the command only lists them")
	if err := parseNoArgs(flags, args); err != nil {
		return err
	}
	ctx := context.Background()
	pool, store, err := openContentStore(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	return prune(ctx, store, *yes, stdout)
}

func prune(ctx context.Context, store *content.Store, yes bool, stdout io.Writer) error {
	find := store.OrphanedFields
	if yes {
		find = store.PruneOrphanedFields
	}
	orphans, pruneErr := find(ctx)
	if pruneErr != nil && len(orphans) == 0 {
		return pruneErr
	}
	if err := printOrphans(stdout, orphans); err != nil || len(orphans) == 0 {
		return errors.Join(err, pruneErr)
	}
	values := 0
	for _, o := range orphans {
		values += o.Values
	}
	if yes {
		return errors.Join(writef(stdout, "values removed from entries, working drafts and releases: %d\n", values), pruneErr)
	}
	return writef(stdout, "nothing was removed; values `sill model prune --yes` would remove for good: %d\n", values)
}

func printOrphans(stdout io.Writer, orphans []content.OrphanedField) error {
	if len(orphans) == 0 {
		return writef(stdout, "every stored custom field value belongs to a declared field\n")
	}
	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	if err := writef(w, "TYPE\tKEY\tENTRIES\n"); err != nil {
		return err
	}
	for _, o := range orphans {
		if err := writef(w, "%s\t%s\t%d\n", o.Type, o.Key, o.Entries); err != nil {
			return err
		}
	}
	return w.Flush()
}

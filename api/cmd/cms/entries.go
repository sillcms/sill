package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

type entriesListOptions struct {
	typ    string
	lang   string
	status string
	limit  int
}

func parseEntriesListArgs(args []string, stderr io.Writer) (entriesListOptions, error) {
	flags := newFlagSet("cms entries list", "usage: cms entries list [--type <post|page>] [--lang <code>] [--status <status>] [--limit <n>]", stderr)
	var opts entriesListOptions
	flags.StringVar(&opts.typ, "type", "", "post or page")
	flags.StringVar(&opts.lang, "lang", "", "language code")
	flags.StringVar(&opts.status, "status", "", "draft, scheduled, published, private or trash")
	flags.IntVar(&opts.limit, "limit", 0, "maximum entries, clamped to 100")
	if err := parseFlags(flags, args); err != nil {
		return opts, err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return opts, errUsage
	}
	return opts, nil
}

func listEntries(args []string, stdout, stderr io.Writer) error {
	opts, err := parseEntriesListArgs(args, stderr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, store, err := openContentStore(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	list, err := store.ListAll(ctx, content.ListFilter{
		Type: opts.typ, Lang: opts.lang, Status: opts.status, Limit: opts.limit,
	})
	if err != nil {
		return fmt.Errorf("list entries: %w", err)
	}
	out := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	if err := writef(out, "ID\tTYPE\tLANG\tSTATUS\tSLUG\tTITLE\tUPDATED_AT\n"); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	for _, e := range list {
		if err := writef(out, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.ID, e.Type, e.Lang, e.Status, e.Slug, e.Title, e.UpdatedAt.Format(time.RFC3339)); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	return out.Flush()
}

type entriesExportOptions struct {
	lang string
}

func parseEntriesExportArgs(args []string, stderr io.Writer) (entriesExportOptions, error) {
	flags := newFlagSet("cms entries export", "usage: cms entries export [--lang <code>]", stderr)
	var opts entriesExportOptions
	flags.StringVar(&opts.lang, "lang", "", "language code")
	if err := parseFlags(flags, args); err != nil {
		return opts, err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return opts, errUsage
	}
	return opts, nil
}

func exportEntries(args []string, stdout, stderr io.Writer) error {
	opts, err := parseEntriesExportArgs(args, stderr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	pool, store, err := openContentStore(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	return writeEntriesExport(ctx, store, opts.lang, stdout)
}

func writeEntriesExport(ctx context.Context, store *content.Store, lang string, stdout io.Writer) error {
	encoder := json.NewEncoder(stdout)
	for after := uuid.Nil; ; {
		batch, err := store.ExportPage(ctx, lang, after, 100)
		if err != nil {
			return fmt.Errorf("export entries: %w", err)
		}
		for _, e := range batch {
			if err := encoder.Encode(e); err != nil {
				return fmt.Errorf("write export: %w", err)
			}
		}
		if len(batch) < 100 {
			return nil
		}
		after = batch[len(batch)-1].ID
	}
}

type entriesImportOptions struct {
	dryRun bool
	file   string
}

func parseEntriesImportArgs(args []string, stderr io.Writer) (entriesImportOptions, error) {
	flags := newFlagSet("cms entries import", "usage: cms entries import [--dry-run] <file.jsonl>", stderr)
	var opts entriesImportOptions
	flags.BoolVar(&opts.dryRun, "dry-run", false, "validate without writing")
	if err := parseFlags(flags, args); err != nil {
		return opts, err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return opts, errUsage
	}
	opts.file = flags.Arg(0)
	return opts, nil
}

func importEntriesCommand(args []string, stdout, stderr io.Writer) error {
	opts, err := parseEntriesImportArgs(args, stderr)
	if err != nil {
		return err
	}
	file, err := os.Open(opts.file)
	if err != nil {
		return fmt.Errorf("open import: %w", err)
	}
	defer func() { _ = file.Close() }()

	if opts.dryRun {
		count, _, err := importEntries(context.Background(), nil, file, true)
		if err != nil {
			return err
		}
		if err := writef(stdout, "validated %d entries\n", count); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pool, store, err := openContentStore(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	count, coverless, err := importEntries(ctx, store, file, false)
	if err != nil {
		return err
	}
	if len(coverless) > 0 {
		if err := writef(stderr, "%d entries imported without their cover image, which is not in this media library: %s\n",
			len(coverless), strings.Join(coverless, ", ")); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if err := writef(stdout, "imported %d entries\n", count); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

func importEntries(ctx context.Context, store *content.Store, input io.Reader, dryRun bool) (int, []string, error) {
	reader := bufio.NewReader(input)
	items := []content.ImportEntry{}
	for lineNumber := 1; ; lineNumber++ {
		line, readErr := reader.ReadBytes('\n')
		if len(line) != 0 {
			item, err := readImportEntry(line)
			if len(bytes.TrimSpace(line)) == 0 {
				err = errors.New("empty line")
			}
			if err != nil {
				return len(items), nil, fmt.Errorf("line %d: %w", lineNumber, err)
			}
			items = append(items, item)
		}
		if errors.Is(readErr, io.EOF) {
			if dryRun {
				return len(items), nil, nil
			}
			coverless, err := store.ImportEntries(ctx, items)
			if err != nil {
				return 0, nil, err
			}
			return len(items), coverless, nil
		}
		if readErr != nil {
			return len(items), nil, fmt.Errorf("read import: %w", readErr)
		}
	}
}

func readImportEntry(line []byte) (content.ImportEntry, error) {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	var entry content.Entry
	if err := decoder.Decode(&entry); err != nil {
		return content.ImportEntry{}, fmt.Errorf("invalid JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return content.ImportEntry{}, errors.New("line must contain one JSON object")
	}

	in := content.Input{
		Type:         entry.Type,
		Slug:         entry.Slug,
		Lang:         entry.Lang,
		Title:        entry.Title,
		Body:         entry.Body,
		SEO:          entry.SEO,
		PublishAt:    entry.PublishAt,
		CoverMediaID: content.OptionalID{Set: true, ID: entry.CoverMediaID},
		Excerpt:      &entry.Excerpt,
	}
	if entry.TranslationGroup != uuid.Nil {
		in.TranslationGroup = &entry.TranslationGroup
	}
	if err := in.Validate(); err != nil {
		return content.ImportEntry{}, err
	}
	status := entry.Status
	if status == "" {
		status = "draft"
	}
	if !content.ValidStatus(status) {
		return content.ImportEntry{}, errors.New("status must be draft, scheduled, published, private or trash")
	}
	if status == "scheduled" {
		if in.PublishAt == nil {
			return content.ImportEntry{}, errors.New("publish_at is required when status is scheduled")
		}
		if !in.PublishAt.After(time.Now()) {
			return content.ImportEntry{}, errors.New("publish_at must be in the future when status is scheduled")
		}
	}
	return content.ImportEntry{Input: in, Status: status, PublishedAt: entry.PublishedAt}, nil
}

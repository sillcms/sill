package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
)

type entriesListOptions struct {
	typ    string
	lang   string
	status string
	limit  int
}

func parseEntriesListArgs(args []string, stderr io.Writer) (entriesListOptions, error) {
	flags := newFlagSet("sill entries list", "usage: sill entries list [--type <type>] [--lang <code>] [--status <status>] [--limit <n>]", stderr)
	var opts entriesListOptions
	flags.StringVar(&opts.typ, "type", "", "a declared content type, such as post or page")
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
	flags := newFlagSet("sill entries export", "usage: sill entries export [--lang <code>]", stderr)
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
	_, err := store.ExportJSONL(ctx, lang, stdout, nil, nil)
	return err
}

type entriesImportOptions struct {
	dryRun bool
	file   string
	bundle string
}

func parseEntriesImportArgs(args []string, stderr io.Writer) (entriesImportOptions, error) {
	flags := newFlagSet("sill entries import", "usage: sill entries import [--dry-run] <file.jsonl>\n       sill entries import [--dry-run] --bundle <directory-or-zip>", stderr)
	var opts entriesImportOptions
	flags.BoolVar(&opts.dryRun, "dry-run", false, "validate without writing")
	flags.StringVar(&opts.bundle, "bundle", "", "export bundle directory or zip")
	if err := parseFlags(flags, args); err != nil {
		return opts, err
	}
	if opts.bundle != "" {
		if flags.NArg() != 0 {
			flags.Usage()
			return opts, errUsage
		}
		return opts, nil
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
	if opts.bundle != "" {
		return importBundleCommand(opts, stdout, stderr)
	}
	file, err := os.Open(opts.file)
	if err != nil {
		return fmt.Errorf("open import: %w", err)
	}
	defer func() { _ = file.Close() }()

	if opts.dryRun {
		items, _, err := importEntries(context.Background(), nil, file, true)
		if err != nil {
			return err
		}
		if err := writef(stdout, "validated %d entries\n", len(items)); err != nil {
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
	items, dropped, err := importEntries(ctx, store, file, false)
	if err != nil {
		return err
	}
	if err := reportImportWarnings(items, dropped, stderr); err != nil {
		return err
	}
	if err := writef(stdout, "imported %d entries\n", len(items)); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

func reportImportWarnings(items []content.ImportEntry, dropped []string, stderr io.Writer) error {
	// ImportEntries names a lost link after the entry: "post/en/a fields.speaker".
	links := slices.DeleteFunc(slices.Clone(dropped), func(d string) bool { return !strings.Contains(d, " ") })
	coverless := slices.DeleteFunc(dropped, func(d string) bool { return strings.Contains(d, " ") })
	if len(coverless) > 0 {
		if err := writef(stderr, "%d entries imported without their cover image, which is not in this media library: %s\n",
			len(coverless), strings.Join(coverless, ", ")); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if len(links) > 0 {
		if err := writef(stderr, "%d custom field links left out, because this site does not have the file or entry: %s\n",
			len(links), strings.Join(links, ", ")); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}

	scheduled := 0
	for _, item := range items {
		if item.Status == "scheduled" {
			scheduled++
		}
	}
	if scheduled > 0 {
		if err := writef(stderr, "%d scheduled entries were imported without a user to publish them: "+
			"schedule them again in the admin, or they go back to draft when they are due\n", scheduled); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	return nil
}

func importEntries(ctx context.Context, store *content.Store, input io.Reader, dryRun bool) ([]content.ImportEntry, []string, error) {
	items, err := parseImportEntries(input)
	if err != nil || dryRun {
		return items, nil, err
	}
	dropped, err := store.ImportEntries(ctx, items)
	if err != nil {
		return nil, nil, err
	}
	return items, dropped, nil
}

func parseImportEntries(input io.Reader) ([]content.ImportEntry, error) {
	reader := bufio.NewReader(input)
	items := []content.ImportEntry{}
	lines := map[uuid.UUID]int{}
	itemLines := []int{}
	for lineNumber := 1; ; lineNumber++ {
		line, readErr := reader.ReadBytes('\n')
		if len(line) != 0 {
			item, err := readImportEntry(line)
			if len(bytes.TrimSpace(line)) == 0 {
				err = errors.New("empty line")
			}
			if first, repeated := lines[item.SourceID]; err == nil && repeated && item.SourceID != uuid.Nil {
				err = fmt.Errorf("the id is already used on line %d", first)
			}
			if err != nil {
				// The first invalid line is the one to name.
				if earlier := checkFile(items, itemLines); earlier != nil {
					return items, earlier
				}
				return items, fmt.Errorf("line %d: %w", lineNumber, err)
			}
			items = append(items, item)
			itemLines = append(itemLines, lineNumber)
			lines[item.SourceID] = lineNumber
		}
		if errors.Is(readErr, io.EOF) {
			if err := checkFile(items, itemLines); err != nil {
				return items, err
			}
			return items, nil
		}
		if readErr != nil {
			return items, fmt.Errorf("read import: %w", readErr)
		}
	}
}

// checkFile refuses what an import of items would refuse on any site and only
// the lines together show: a link to an entry of another type, two values for a
// shared field in one translation group, custom fields that are too large with
// the ones a translation shares, and a unique value used twice in one type and
// language.
func checkFile(items []content.ImportEntry, lines []int) error {
	type fileValue struct {
		raw  json.RawMessage
		line int
	}
	inFile := map[uuid.UUID]int{}
	for i, item := range items {
		if item.SourceID != uuid.Nil {
			inFile[item.SourceID] = i
		}
	}
	// A site without the target of a required link refuses the whole file, so
	// every site that takes the file has these.
	required := map[string]bool{}
	for _, item := range items {
		t, _ := content.DeclaredModel().Type(item.Input.Type)
		sent, err := model.ParseValues(item.Input.Fields)
		if err != nil {
			continue // named with its line below
		}
		for _, f := range t.Fields {
			if f.Required && (f.Kind == model.KindMedia || f.Kind == model.KindReference) {
				for _, id := range f.IDs(sent) {
					required[string(f.Kind)+id.String()] = true
				}
			}
		}
	}
	optionalLink := func(f model.FieldDef) bool {
		return (f.Kind == model.KindMedia || f.Kind == model.KindReference) && !f.Required
	}
	// keptIDs is what every site keeps of an optional link: an import leaves one
	// out where the site lacks its target.
	keptIDs := func(f model.FieldDef, raw json.RawMessage) (kept []string) {
		for _, id := range f.IDs(model.Values{f.Key: raw}) {
			if _, ok := inFile[id]; required[string(f.Kind)+id.String()] || ok && f.Kind == model.KindReference {
				kept = append(kept, id.String())
			}
		}
		return kept
	}
	// sure is what every site keeps of a value, in one form for equal values.
	sure := func(f model.FieldDef, raw json.RawMessage) string {
		if optionalLink(f) {
			return strings.Join(keptIDs(f, raw), " ")
		}
		return jsonbForm(raw)
	}
	sharedKey := func(item content.ImportEntry, f model.FieldDef) string {
		if f.Translatable || item.Input.TranslationGroup == nil {
			return ""
		}
		return strings.Join([]string{item.Input.Type, item.Input.TranslationGroup.String(), f.Key}, "\x00")
	}
	values := make([]model.Values, len(items))
	shared := map[string]fileValue{}
	for i, item := range items {
		t, _ := content.DeclaredModel().Type(item.Input.Type)
		sent, err := model.ParseValues(item.Input.Fields)
		if err == nil {
			values[i], err = t.Check(sent)
		}
		if err != nil {
			return fmt.Errorf("line %d: %w", lines[i], err)
		}
		for _, f := range t.Fields {
			key := sharedKey(item, f)
			if raw, ok := values[i][f.Key]; ok && key != "" && shared[key].line == 0 {
				shared[key] = fileValue{raw, lines[i]}
			}
		}
	}
	unique := map[string]int{}
	for i, item := range items {
		t, _ := content.DeclaredModel().Type(item.Input.Type)
		// known is what every site stores of the entry's fields. unknown are the
		// fields it can store another value for, or none.
		known, unknown := maps.Clone(values[i]), []string{}
		for _, f := range t.Fields {
			raw, sent := values[i][f.Key]
			if f.Kind == model.KindReference {
				for _, id := range f.IDs(values[i]) {
					if target, ok := inFile[id]; ok && items[target].Input.Type != f.TargetType {
						return fmt.Errorf("line %d: %s must link to an existing %s, but line %d is of type %s",
							lines[i], f.Label, f.TargetType, lines[target], items[target].Input.Type)
					}
				}
			}
			if first, ok := shared[sharedKey(item, f)]; ok {
				if !sent {
					raw = first.raw
				} else if sure(f, raw) != sure(f, first.raw) {
					return fmt.Errorf("line %d: %s is the same in every language, but line %d has another value", lines[i], f.Label, first.line)
				}
				known[f.Key] = raw
			} else if sharedKey(item, f) != "" {
				unknown = append(unknown, f.Key)
			}
			if kept := keptIDs(f, raw); optionalLink(f) && len(kept) < len(f.IDs(model.Values{f.Key: raw})) {
				var err error
				if known[f.Key], err = json.Marshal(kept); err != nil {
					return fmt.Errorf("line %d: %w", lines[i], err)
				}
			}
			if !f.Unique || sure(f, raw) == "" {
				continue
			}
			key := strings.Join([]string{item.Input.Type, item.Input.Lang, f.Key, jsonbForm(raw)}, "\x00")
			if first, ok := unique[key]; ok {
				return fmt.Errorf("line %d: %s is already used on line %d", lines[i], f.Label, first)
			}
			unique[key] = lines[i]
		}
		least := t.Merge(nil, known)
		for _, key := range unknown {
			delete(least, key)
		}
		stored, err := least.JSON()
		if err != nil {
			return fmt.Errorf("line %d: %w", lines[i], err)
		}
		if content.StoredSize(stored) > content.MaxFieldsBytes {
			return fmt.Errorf("line %d: fields are too large with the ones that are the same in every language: at most %d KiB together", lines[i], content.MaxFieldsBytes>>10)
		}
	}
	return nil
}

// jsonbForm is a checked field value in a form that is the same for values
// PostgreSQL holds equal, as 1000 and 1e3 are, and empty for none.
func jsonbForm(raw json.RawMessage) string {
	if string(raw) == "null" {
		return ""
	}
	if n, ok := new(big.Rat).SetString(string(raw)); ok {
		return n.RatString()
	}
	return string(raw)
}

// checkAdminOnly refuses a value that the exporting site shows only in the
// admin and this site would show to everyone.
func checkAdminOnly(entry content.ExportedEntry) error {
	t, _ := content.DeclaredModel().Type(entry.Type)
	values, err := model.ParseValues(entry.Fields)
	if err != nil {
		return err
	}
	for _, f := range t.Fields {
		if _, sent := values[f.Key]; sent && !f.AdminOnly && slices.Contains(entry.AdminOnlyFields, f.Key) {
			return fmt.Errorf("fields.%s is admin-only on the site that made the export and public on this one: mark the field AdminOnly() here, or take the value out of the file", f.Key)
		}
	}
	return nil
}

func readImportEntry(line []byte) (content.ImportEntry, error) {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	var entry content.ExportedEntry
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
		Fields:       entry.Fields,
	}
	if entry.TranslationGroup != uuid.Nil {
		in.TranslationGroup = &entry.TranslationGroup
	}
	if err := in.ValidateFor(content.DeclaredModel()); err != nil {
		return content.ImportEntry{}, err
	}
	if err := checkAdminOnly(entry); err != nil {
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
	return content.ImportEntry{Input: in, Status: status, PublishedAt: entry.PublishedAt, SourceID: entry.ID}, nil
}

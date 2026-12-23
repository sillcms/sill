package cli

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestParseEntriesListArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    entriesListOptions
		wantErr bool
	}{
		{name: "defaults", want: entriesListOptions{}},
		{name: "all filters", args: []string{"--type", "post", "--lang", "en", "--status", "published", "--limit", "25"},
			want: entriesListOptions{typ: "post", lang: "en", status: "published", limit: 25}},
		{name: "equals syntax", args: []string{"--type=page", "--lang=de", "--status=draft", "--limit=10"},
			want: entriesListOptions{typ: "page", lang: "de", status: "draft", limit: 10}},
		{name: "bad limit", args: []string{"--limit", "many"}, wantErr: true},
		{name: "extra argument", args: []string{"posts"}, wantErr: true},
		{name: "unknown flag", args: []string{"--offset", "10"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseEntriesListArgs(tt.args, io.Discard)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseEntriesListArgs(%v) error = %v, wantErr %v", tt.args, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("parseEntriesListArgs(%v) = %+v, want %+v", tt.args, got, tt.want)
			}
		})
	}
}

func TestParseEntriesExportArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    entriesExportOptions
		wantErr bool
	}{
		{name: "all languages"},
		{name: "language", args: []string{"--lang", "en"}, want: entriesExportOptions{lang: "en"}},
		{name: "extra argument", args: []string{"out.jsonl"}, wantErr: true},
		{name: "unknown flag", args: []string{"--type", "post"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseEntriesExportArgs(tt.args, io.Discard)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseEntriesExportArgs(%v) error = %v, wantErr %v", tt.args, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("parseEntriesExportArgs(%v) = %+v, want %+v", tt.args, got, tt.want)
			}
		})
	}
}

func TestParseEntriesImportArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    entriesImportOptions
		wantErr bool
	}{
		{name: "file", args: []string{"entries.jsonl"}, want: entriesImportOptions{file: "entries.jsonl"}},
		{name: "dry run", args: []string{"--dry-run", "entries.jsonl"}, want: entriesImportOptions{dryRun: true, file: "entries.jsonl"}},
		{name: "bundle", args: []string{"--bundle", "bundle.zip"}, want: entriesImportOptions{bundle: "bundle.zip"}},
		{name: "dry run bundle", args: []string{"--dry-run", "--bundle", "bundle.zip"}, want: entriesImportOptions{dryRun: true, bundle: "bundle.zip"}},
		{name: "bundle with file", args: []string{"--bundle", "bundle.zip", "entries.jsonl"}, wantErr: true},
		{name: "missing file", wantErr: true},
		{name: "extra argument", args: []string{"one.jsonl", "two.jsonl"}, wantErr: true},
		{name: "unknown flag", args: []string{"--force", "entries.jsonl"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseEntriesImportArgs(tt.args, io.Discard)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseEntriesImportArgs(%v) error = %v, wantErr %v", tt.args, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("parseEntriesImportArgs(%v) = %+v, want %+v", tt.args, got, tt.want)
			}
		})
	}
}

func TestRunCLIUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "no command"},
		{name: "unknown command", args: []string{"unknown"}},
		{name: "unknown user command", args: []string{"user", "disable"}},
		{name: "missing entries command", args: []string{"entries"}},
		{name: "user create extra argument", args: []string{"user", "create", "--email", "a@example.test", "--name", "A", "--role", "editor", "extra"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tt.args, &stdout, &stderr); code != 2 {
				t.Fatalf("Run(%v) code = %d, want 2", tt.args, code)
			}
			if !strings.Contains(stderr.String(), "usage: sill") {
				t.Errorf("Run(%v) stderr = %q, want usage", tt.args, stderr.String())
			}
		})
	}
}

func TestRunCLIHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "list", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("Run(entries list --help) code = %d, want 0", code)
	}
	if !strings.Contains(stderr.String(), "usage: sill entries list") {
		t.Errorf("Run(entries list --help) stderr = %q, want command usage", stderr.String())
	}
}

func TestImportEntriesDryRunStopsOnFirstErrorWithLineNumber(t *testing.T) {
	input := strings.Join([]string{
		`{"type":"post","slug":"one","lang":"en","title":"One"}`,
		`{"type":"post","slug":"bad slug","lang":"en","title":"Bad"}`,
		`not json`,
	}, "\n") + "\n"
	items, _, err := importEntries(t.Context(), nil, strings.NewReader(input), true)
	if err == nil {
		t.Fatal("importEntries dry run error = nil, want invalid line")
	}
	if len(items) != 1 {
		t.Errorf("importEntries dry run count = %d, want 1 valid line before the error", len(items))
	}
	if !strings.Contains(err.Error(), "line 2:") {
		t.Errorf("importEntries dry run error = %q, want line 2", err)
	}
	if errors.Is(err, errUsage) {
		t.Errorf("importEntries dry run error = %v, want a validation failure, not usage", err)
	}
}

func TestImportEntriesRejectsBlankLine(t *testing.T) {
	input := `{"type":"post","slug":"one","lang":"en","title":"One"}` + "\n\n"
	_, _, err := importEntries(t.Context(), nil, strings.NewReader(input), true)
	if err == nil || !strings.Contains(err.Error(), "line 2: empty line") {
		t.Fatalf("importEntries blank line error = %v, want line 2 empty line", err)
	}
}

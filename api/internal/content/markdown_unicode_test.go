package content_test

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func TestMarkdownAndCopyUnicodeSlugs(t *testing.T) {
	f := newFieldsFixture(t)

	entry := f.create(t, validInput("שלום-עולם", "en"))
	if got := content.MarkdownFileName(entry); got != "שלום-עולם.md" {
		t.Fatalf("MarkdownFileName = %q, want raw UTF-8 slug.md", got)
	}
	raw, _, err := f.ExportMarkdownZip(t.Context(), []uuid.UUID{entry.ID}, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 1 || archive.File[0].Name != "שלום-עולם.md" {
		names := []string{}
		for _, file := range archive.File {
			names = append(names, file.Name)
		}
		t.Fatalf("zip names = %q, want the raw UTF-8 file name", names)
	}

	imported, _, err := f.ImportMarkdown(t.Context(), "file.md", []byte("---\ntitle: שלום חברים\n---\n"), f.editor)
	if err != nil {
		t.Fatalf("import Hebrew title: %v", err)
	}
	if imported.Slug != "שלום-חברים" {
		t.Fatalf("imported slug = %q, want שלום-חברים", imported.Slug)
	}

	long := validInput(strings.Repeat("日", 64), "en")
	source := f.create(t, long)
	copied, err := f.Duplicate(t.Context(), source.ID, f.editor)
	if err != nil {
		t.Fatalf("duplicate a 192-byte slug: %v", err)
	}
	want := strings.Repeat("日", 63) + "-copy"
	if copied.Slug != want || !utf8.ValidString(copied.Slug) || len(copied.Slug) > 200 {
		t.Fatalf("copy slug = %q (%d bytes), want %q", copied.Slug, len(copied.Slug), want)
	}
}

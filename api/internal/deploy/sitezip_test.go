package deploy_test

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"gocms/api/internal/deploy"
)

func writeBuildFile(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readZip(t *testing.T, path string) map[string][]byte {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer func() { _ = r.Close() }()
	files := map[string][]byte{}
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s in zip: %v", f.Name, err)
		}
		body, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s in zip: %v", f.Name, err)
		}
		if files[f.Name] != nil {
			t.Fatalf("zip has %s twice", f.Name)
		}
		files[f.Name] = body
	}
	return files
}

func TestWriteSiteZipContainsExactlyTheBuildFiles(t *testing.T) {
	build := t.TempDir()
	out := filepath.Join(t.TempDir(), "site.zip")
	want := map[string]string{
		"index.html":          "<h1>home</h1>",
		"blog/index.html":     "<h1>blog</h1>",
		"_headers":            "/*\n  X-Test: yes\n",
		"_redirects":          "/old /new 301\n",
		"_astro/app.123.css":  "body{color:black}",
		".well-known/ai.txt":  "ai",
		"media/2026/cat.webp": "image-bytes",
	}
	for name, body := range want {
		writeBuildFile(t, build, name, body)
	}

	if err := deploy.WriteSiteZip(build, out); err != nil {
		t.Fatalf("WriteSiteZip: %v", err)
	}
	got := readZip(t, out)
	if len(got) != len(want) {
		t.Fatalf("zip files = %d, want %d: %v", len(got), len(want), got)
	}
	for name, body := range want {
		if !bytes.Equal(got[name], []byte(body)) {
			t.Errorf("%s bytes = %q, want %q", name, got[name], body)
		}
	}
}

func TestWriteSiteZipRefusesALinkOutOfTheBuild(t *testing.T) {
	build := t.TempDir()
	outside := t.TempDir()
	writeBuildFile(t, build, "index.html", "<h1>home</h1>")
	writeBuildFile(t, outside, "secret.txt", "secret")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(build, "linked.txt")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site.zip")

	err := deploy.WriteSiteZip(build, out)
	if err == nil {
		t.Fatal("WriteSiteZip followed a link out of the build")
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Fatal("a refused link left a ZIP behind")
	}
}

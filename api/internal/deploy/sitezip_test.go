package deploy_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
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

	if err := deploy.WriteSiteZip(context.Background(), build, out); err != nil {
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

	err := deploy.WriteSiteZip(context.Background(), build, out)
	if err == nil {
		t.Fatal("WriteSiteZip followed a link out of the build")
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Fatal("a refused link left a ZIP behind")
	}
}

func TestWriteSiteZipConcurrentRunsLeaveOneWholeZIP(t *testing.T) {
	out := filepath.Join(t.TempDir(), "site.zip")
	builds := make([]string, 2)
	for i := range builds {
		builds[i] = t.TempDir()
		writeBuildFile(t, builds[i], "index.html", string(rune('A'+i)))
		writeBuildFile(t, builds[i], "_astro/app.css", string(rune('a'+i)))
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, build := range builds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- deploy.WriteSiteZip(context.Background(), build, out)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("WriteSiteZip: %v", err)
		}
	}

	got := readZip(t, out)
	first := map[string][]byte{"index.html": []byte("A"), "_astro/app.css": []byte("a")}
	second := map[string][]byte{"index.html": []byte("B"), "_astro/app.css": []byte("b")}
	matches := func(want map[string][]byte) bool {
		if len(got) != len(want) {
			return false
		}
		for name, body := range want {
			if !bytes.Equal(got[name], body) {
				return false
			}
		}
		return true
	}
	if !matches(first) && !matches(second) {
		t.Fatalf("zip mixed two runs: %v", got)
	}
}

func TestWriteSiteZipRefusesADirectoryLinkCycle(t *testing.T) {
	build := t.TempDir()
	writeBuildFile(t, build, "index.html", "<h1>home</h1>")
	writeBuildFile(t, build, "assets/style.css", "body{}")
	if err := os.Symlink("..", filepath.Join(build, "assets", "parent")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site.zip")

	err := deploy.WriteSiteZip(context.Background(), build, out)
	if err == nil {
		t.Fatal("WriteSiteZip followed a directory link back into the build")
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Fatal("a refused directory link left a ZIP behind")
	}
}

// cancelOncePackaging cancels itself when the packaging run has made its
// temporary file, so the cancel lands after the run started.
type cancelOncePackaging struct {
	context.Context
	cancel context.CancelFunc
	outDir string
}

func (c cancelOncePackaging) Err() error {
	if started, _ := filepath.Glob(filepath.Join(c.outDir, ".sitezip-*")); len(started) != 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestWriteSiteZipStopsWhenCanceled(t *testing.T) {
	build := t.TempDir()
	writeBuildFile(t, build, "index.html", "<h1>home</h1>")
	outDir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	err := deploy.WriteSiteZip(cancelOncePackaging{ctx, cancel, outDir}, build, filepath.Join(outDir, "site.zip"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("WriteSiteZip canceled while packaging = %v, want context.Canceled", err)
	}
	left, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("a canceled packaging run left %v behind", left)
	}
}

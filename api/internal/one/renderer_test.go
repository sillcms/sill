package one

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildRendererBuildsServerOutputWithoutSecrets(t *testing.T) {
	root := t.TempDir()
	bun := filepath.Join(root, "bun")
	record := filepath.Join(root, "record")
	script := "#!/bin/sh\n" +
		"printf 'args=%s\\n' \"$*\" > '" + record + "'\n" +
		"printf 'pwd=%s\\n' \"$PWD\" >> '" + record + "'\n" +
		"env >> '" + record + "'\n" +
		"mkdir -p \"$ASTRO_OUT_DIR/server\"\n" +
		"touch \"$ASTRO_OUT_DIR/server/entry.mjs\"\n"
	if err := os.WriteFile(bun, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake bun: %v", err)
	}
	webDir := filepath.Join(root, "web")
	if err := os.MkdirAll(filepath.Join(webDir, "node_modules"), 0o755); err != nil {
		t.Fatalf("mkdir web: %v", err)
	}
	layout := RendererLayout{
		BunPath:   bun,
		WebDir:    webDir,
		OutputDir: filepath.Join(root, "renderer-dist"),
		CacheDir:  filepath.Join(root, "renderer-cache"),
	}
	env := []string{
		"SITE_URL=https://www.example.com",
		"CMS_MEDIA_URL=http://127.0.0.1:8080",
		"DATABASE_URL=postgres://secret",
		"SESSION_ENCRYPTION_KEY=secret",
	}
	err := BuildRenderer(context.Background(), layout, env, io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("BuildRenderer: %v", err)
	}
	link, err := os.Readlink(filepath.Join(layout.OutputDir, "node_modules"))
	if err != nil {
		t.Fatalf("renderer node_modules link: %v", err)
	}
	if link != filepath.Join(webDir, "node_modules") {
		t.Fatalf("renderer node_modules link = %q, want %q", link, filepath.Join(webDir, "node_modules"))
	}
	got := readFile(t, record)
	for _, want := range []string{
		"args=run build",
		"pwd=" + realPath(t, webDir),
		"OUTPUT=server",
		"ASTRO_OUT_DIR=" + layout.OutputDir,
		"ASTRO_CACHE_DIR=" + layout.CacheDir,
		"SITE_URL=https://www.example.com",
		"CMS_MEDIA_URL=http://127.0.0.1:8080",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("build record =\n%s\nwant %q", got, want)
		}
	}
	for _, secret := range []string{"DATABASE_URL=", "SESSION_ENCRYPTION_KEY="} {
		if strings.Contains(got, secret) {
			t.Errorf("build record contains secret environment %q", secret)
		}
	}
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return real
}

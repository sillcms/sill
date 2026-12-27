package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckExportDirRejectsOverlapWithPublicDirs(t *testing.T) {
	for _, tc := range []struct {
		name string
		// Paths are relative to a fresh temporary root; link names a symlink
		// to target, which exists unless dangling is set.
		mediaDriver, media, static, export, link, target string
		dangling                                         bool
		wantErr                                          string
	}{
		{name: "separate", mediaDriver: "local", media: "media", static: "site", export: "private"},
		{name: "similar prefix", mediaDriver: "local", media: "media", static: "site", export: "media-exports"},
		{name: "export is media", mediaDriver: "local", media: "media", static: "site", export: "media", wantErr: "MEDIA_DIR"},
		{name: "export inside media", mediaDriver: "local", media: "media", static: "site", export: "media/private", wantErr: "MEDIA_DIR"},
		{name: "media is the object directory", mediaDriver: "local", media: "root/exports", static: "site", export: "root", wantErr: "MEDIA_DIR"},
		{name: "media inside the object directory", mediaDriver: "local", media: "root/exports/media", static: "site", export: "root", wantErr: "MEDIA_DIR"},
		{name: "export inside static output", mediaDriver: "local", media: "media", static: "site", export: "site/private", wantErr: "STATIC_OUTPUT_DIR"},
		{name: "static output is the object directory", mediaDriver: "local", media: "media", static: "root/exports", export: "root", wantErr: "STATIC_OUTPUT_DIR"},
		{name: "export inside media in other letters", mediaDriver: "local", media: "media", static: "site", export: "MEDIA/private", wantErr: "MEDIA_DIR"},
		{name: "media on s3", mediaDriver: "s3", media: "root/exports", static: "site", export: "root"},
		{name: "through an existing symlink", mediaDriver: "local", media: "media", static: "site", export: "link/private", link: "link", target: "media", wantErr: "MEDIA_DIR"},
		{name: "a symlink out of media", mediaDriver: "local", media: "media", static: "site", export: "media/link", link: "media/link", target: "private", wantErr: "MEDIA_DIR"},
		{name: "through a dangling symlink", mediaDriver: "local", media: "missing/media", static: "site", export: "link/private", link: "link", target: "missing/media", dangling: true, wantErr: "EXPORT_DIR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			at := func(p string) string { return filepath.Join(root, p) }
			if tc.link != "" && !tc.dangling {
				if err := os.MkdirAll(at(tc.target), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.link != "" {
				if err := os.MkdirAll(filepath.Dir(at(tc.link)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(at(tc.target), at(tc.link)); err != nil {
					t.Fatal(err)
				}
			}
			c := Config{MediaDriver: tc.mediaDriver, MediaDir: at(tc.media), StaticOutputDir: at(tc.static), ExportDir: at(tc.export)}
			err := c.CheckExportDir("exports")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("CheckExportDir: %v", err)
				}
				return
			}
			if err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) && !strings.Contains(err.Error(), "overlap "+tc.wantErr) {
				t.Fatalf("CheckExportDir err = %v, want a %s refusal", err, tc.wantErr)
			}
		})
	}
}

func TestCheckExportDirRefusesALinkThroughMediaAndTheWebDir(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, p) }
	for _, dir := range []string{"media", "private", "web"} {
		if err := os.Mkdir(at(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The relative target is resolved from the directory the link is in.
	for link, target := range map[string]string{"media/out": "../private", "alias": at("media/out")} {
		if err := os.Symlink(target, at(link)); err != nil {
			t.Fatal(err)
		}
	}
	for export, want := range map[string]string{"alias": "MEDIA_DIR", "web/private": "WEB_DIR", "private": ""} {
		c := Config{MediaDriver: "local", MediaDir: at("media"), StaticOutputDir: at("site"), WebDir: at("web"), ExportDir: at(export)}
		err := c.CheckExportDir("exports")
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), "overlap "+want)) {
			t.Errorf("CheckExportDir with EXPORT_DIR=%s err = %v, want refusal %q", export, err, want)
		}
	}
}

// The stock image runs as an unprivileged user that may not be able to create
// the default static output directory, which only the static publisher needs.
func TestCheckExportDirSkipsMissingStaticDirWithoutStaticPublisher(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := Config{
		MediaDriver: "local", MediaDir: filepath.Join(root, "media"), ExportDir: filepath.Join(root, "private"),
		StaticOutputDir: filepath.Join(file, "site"), Publishers: []string{"cache"},
	}
	if err := c.CheckExportDir("exports"); err != nil {
		t.Fatalf("CheckExportDir with the cache publisher: %v", err)
	}
	c.Publishers = []string{"cache", "static"}
	if err := c.CheckExportDir("exports"); err == nil || !strings.HasPrefix(err.Error(), "STATIC_OUTPUT_DIR") {
		t.Fatalf("CheckExportDir with the static publisher err = %v, want a STATIC_OUTPUT_DIR error", err)
	}
}

func TestCheckExportDirRefusesAStaticDirItCannotReach(t *testing.T) {
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	for _, dir := range []string{filepath.Join(root, "site"), locked} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "site"), filepath.Join(locked, "site")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, err := os.Stat(filepath.Join(locked, "site")); err == nil {
		t.Skip("this user can enter every directory")
	}
	c := Config{
		MediaDriver: "local", MediaDir: filepath.Join(root, "media"), Publishers: []string{"cache"},
		StaticOutputDir: filepath.Join(locked, "site"), ExportDir: filepath.Join(root, "site", "private"),
	}
	if err := c.CheckExportDir("exports"); err == nil || !strings.HasPrefix(err.Error(), "STATIC_OUTPUT_DIR: ") {
		t.Fatalf("CheckExportDir err = %v, want it to name STATIC_OUTPUT_DIR", err)
	}
}

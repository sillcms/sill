package deploy

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSiteZipOpenRereadsStateWhenTheFileDisappears(t *testing.T) {
	pool := openHookTestDB(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	oldName := ".site-zip-old.zip"
	newName := ".site-zip-new.zip"
	if err := os.WriteFile(filepath.Join(outputDir, oldName), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, newName), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	writeState := func(token, name, contents string) {
		t.Helper()
		body, err := json.Marshal(siteZipState{
			Token: token, File: name,
			SiteZipStatus: SiteZipStatus{Status: "ready", SiteURL: "https://site.example", Files: 1, SizeBytes: int64(len(contents)), CreatedAt: &createdAt},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outputDir, siteZipStateFile), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeState("old-run", oldName, "old")

	publisher := &StaticPublisher{Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test"}
	store := NewSiteZipStore(pool, nil, publisher, "https://site.example")
	var replace sync.Once
	store.beforeOpenHook = func() {
		replace.Do(func() {
			writeState("new-run", newName, "new")
			if err := os.Remove(filepath.Join(outputDir, oldName)); err != nil {
				t.Errorf("remove the replaced ZIP: %v", err)
			}
		})
	}

	st, file, err := store.Open(t.Context())
	if err != nil {
		t.Fatalf("open after the replacement removed the old file: %v", err)
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(file)
	if err != nil {
		t.Fatalf("read the replacement ZIP: %v", err)
	}
	if string(body) != "new" {
		t.Fatalf("open read %q, want the replacement file", body)
	}
	if st.Files != 1 || st.SizeBytes != 3 || st.CreatedAt == nil || !st.CreatedAt.Equal(createdAt) {
		t.Fatalf("open status = files %d, size %d, created %v, want the replacement metadata", st.Files, st.SizeBytes, st.CreatedAt)
	}
}

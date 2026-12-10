package deploy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPruneImageCacheKeepsOnlyCopiesTheLatestBuildUses(t *testing.T) {
	cache := t.TempDir()
	assets := t.TempDir()
	for _, name := range []string{"kept_a1.webp", "kept_a1.webp.json", "deleted_b2.webp", "deleted_b2.webp.json"} {
		if err := os.WriteFile(filepath.Join(cache, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(assets, "kept_a1.webp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := pruneImageCache(cache, assets); err != nil {
		t.Fatalf("pruneImageCache: %v", err)
	}
	entries, err := os.ReadDir(cache)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{"kept_a1.webp", "kept_a1.webp.json"}; !slices.Equal(names, want) {
		t.Fatalf("cache after prune = %v, want %v", names, want)
	}
	if err := pruneImageCache(filepath.Join(cache, "missing"), assets); err != nil {
		t.Fatalf("pruneImageCache without a cache = %v, want nil", err)
	}
}

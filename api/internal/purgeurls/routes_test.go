package purgeurls

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestFixedFilesHaveRoutes pins the addresses Expand lists without a path rule
// to the Astro routes that serve them.
func TestFixedFilesHaveRoutes(t *testing.T) {
	for _, p := range slices.Concat(agentIndexes, siteFiles) {
		route := filepath.Join("..", "..", "..", "web", "src", "pages", p[1:]+".ts")
		if _, err := os.Stat(route); err != nil {
			t.Errorf("%s has no route: %v", p, err)
		}
	}
}

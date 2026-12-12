package httpapi

import (
	"encoding/json"
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
)

// An entry saved before its image was replaced still links the old key; the
// public response must link the file's current key.
func TestApplyMediaTextFollowsAReplacedFile(t *testing.T) {
	entry := content.Entry{Body: json.RawMessage(`[{"_type":"image","src":"/media/2026/11/a.png","alt":"kept"}]`)}
	applyMediaText(&entry, map[string]media.Text{"2026/11/a.png": {Key: "2026/12/a-1.png"}})
	var blocks []map[string]any
	if err := json.Unmarshal(entry.Body, &blocks); err != nil {
		t.Fatal(err)
	}
	if blocks[0]["src"] != "/media/2026/12/a-1.png" || blocks[0]["alt"] != "kept" {
		t.Fatalf("block = %v, want src rewritten to the current key and alt kept", blocks[0])
	}
}

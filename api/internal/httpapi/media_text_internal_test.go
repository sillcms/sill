package httpapi

import (
	"encoding/json"
	"strings"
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

// Every link to a replaced file follows it, not only image src: a PDF linked
// from a mark definition or a button, a gallery image and the share image.
// The image also takes the new file's size.
func TestApplyMediaTextFollowsEveryReferenceForm(t *testing.T) {
	const id = "0193a5b6-7c8d-7e9f-8a0b-1c2d3e4f5a6b"
	const pdf = "0193a5b6-7c8d-7e9f-8a0b-1c2d3e4f5a6c"
	entry := content.Entry{
		Body: json.RawMessage(`[
			{"_type":"image","src":"/media/2026/11/` + id + `.png","alt":"a","width":800,"height":600},
			{"_type":"gallery","images":[{"src":"/media/2026/11/` + id + `.png","alt":"","width":800,"height":600}]},
			{"_type":"block","children":[{"_type":"span","text":"doc","marks":["k"]}],"markDefs":[{"_key":"k","_type":"link","href":"/media/2026/11/` + pdf + `.pdf#page=2"}]},
			{"_type":"button","text":"Get it","href":"/media/2026/11/` + pdf + `.pdf"}]`),
		SEO: json.RawMessage(`{"og_image":"/media/2026/11/` + id + `.png"}`),
	}
	w, h := 1200, 900
	keys := entryMediaKeys(entry)
	if len(keys) != 2 {
		t.Fatalf("entryMediaKeys = %v, want the image and the PDF", keys)
	}
	applyMediaText(&entry, map[string]media.Text{
		"2026/11/" + id + ".png":  {Key: "2026/12/" + id + "-1.png", Width: &w, Height: &h},
		"2026/11/" + pdf + ".pdf": {Key: "2026/12/" + pdf + "-1.pdf"},
	})
	body := string(entry.Body)
	for _, want := range []string{
		`"src":"/media/2026/12/` + id + `-1.png"`,
		`"href":"/media/2026/12/` + pdf + `-1.pdf#page=2"`,
		`"href":"/media/2026/12/` + pdf + `-1.pdf"`,
		`"width":1200`, `"height":900`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %s:\n%s", want, body)
		}
	}
	if strings.Contains(body, id+".png") || strings.Contains(body, pdf+".pdf") || strings.Contains(body, `"width":800`) {
		t.Errorf("body still links the old file or size:\n%s", body)
	}
	if got := string(entry.SEO); got != `{"og_image":"/media/2026/12/`+id+`-1.png"}` {
		t.Errorf("seo = %s, want og_image on the current key", got)
	}
}

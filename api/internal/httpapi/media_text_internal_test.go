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
	applyMediaText(&entry, map[string]media.Text{"2026/11/a.png": {Key: "2026/12/a-1.png"}}, testSite)
	var blocks []map[string]any
	if err := json.Unmarshal(entry.Body, &blocks); err != nil {
		t.Fatal(err)
	}
	if blocks[0]["src"] != "/media/2026/12/a-1.png" || blocks[0]["alt"] != "kept" {
		t.Fatalf("block = %v, want src rewritten to the current key and alt kept", blocks[0])
	}
}

const testSite = "https://example.com"

// Every link to a replaced file follows it, not only image src: a PDF linked
// from a mark definition or a button, a gallery image and the share image,
// site-relative or on the site's own host. A link to another host stays. An
// image saved at the old file's natural size takes the new file's size.
func TestApplyMediaTextFollowsEveryReferenceForm(t *testing.T) {
	const id = "0193a5b6-7c8d-7e9f-8a0b-1c2d3e4f5a6b"
	const pdf = "0193a5b6-7c8d-7e9f-8a0b-1c2d3e4f5a6c"
	const other = "https://elsewhere.test/media/2026/11/" + pdf + ".pdf"
	entry := content.Entry{
		Body: json.RawMessage(`[
			{"_type":"image","src":"/media/2026/11/` + id + `.png","alt":"a","width":800,"height":600},
			{"_type":"gallery","images":[{"src":"/media/2026/11/` + id + `.png","alt":"","width":800,"height":600}]},
			{"_type":"block","children":[{"_type":"span","text":"doc","marks":["k","s","x"]}],"markDefs":[
				{"_key":"k","_type":"link","href":"/media/2026/11/` + pdf + `.pdf#page=2"},
				{"_key":"s","_type":"link","href":"https://EXAMPLE.com/media/2026/11/` + pdf + `.pdf?dl=1"},
				{"_key":"x","_type":"link","href":"` + other + `"}]},
			{"_type":"button","text":"Get it","href":"/media/2026/11/` + pdf + `.pdf"}]`),
		SEO: json.RawMessage(`{"og_image":"` + testSite + `/media/2026/11/` + id + `.png"}`),
	}
	oldW, oldH, w, h := 800, 600, 1200, 900
	keys := entryMediaKeys(entry, testSite)
	if len(keys) != 2 {
		t.Fatalf("entryMediaKeys = %v, want the image and the PDF only", keys)
	}
	applyMediaText(&entry, map[string]media.Text{
		"2026/11/" + id + ".png":  {Key: "2026/12/" + id + "-1.png", Width: &w, Height: &h, KeyWidth: &oldW, KeyHeight: &oldH},
		"2026/11/" + pdf + ".pdf": {Key: "2026/12/" + pdf + "-1.pdf"},
	}, testSite)
	body := string(entry.Body)
	for _, want := range []string{
		`"src":"/media/2026/12/` + id + `-1.png"`,
		`"href":"/media/2026/12/` + pdf + `-1.pdf#page=2"`,
		`"href":"https://EXAMPLE.com/media/2026/12/` + pdf + `-1.pdf?dl=1"`,
		`"href":"/media/2026/12/` + pdf + `-1.pdf"`,
		`"href":"` + other + `"`,
		`"width":1200`, `"height":900`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %s:\n%s", want, body)
		}
	}
	if strings.Contains(body, "/media/2026/11/"+id) || strings.Contains(body, "com/media/2026/11/"+pdf) || strings.Contains(body, `"width":800`) {
		t.Errorf("body still links the old file or size:\n%s", body)
	}
	if got := string(entry.SEO); got != `{"og_image":"`+testSite+`/media/2026/12/`+id+`-1.png"}` {
		t.Errorf("seo = %s, want og_image on the current key", got)
	}
}

// A saved width and height are the editor's: only an image saved at the old
// file's natural size, the size the picker inserted, takes the new size. A
// crop or a scaled size stays, and so does any size on the current key.
func TestApplyMediaTextKeepsTheEditorsImageSize(t *testing.T) {
	const id = "0193a5b6-7c8d-7e9f-8a0b-1c2d3e4f5a6b"
	oldW, oldH, w, h := 800, 600, 1200, 400
	old := "2026/11/" + id + ".png"
	current := "2026/12/" + id + "-1.png"
	texts := map[string]media.Text{
		old:     {Key: current, Width: &w, Height: &h, KeyWidth: &oldW, KeyHeight: &oldH},
		current: {Key: current, Width: &w, Height: &h, KeyWidth: &w, KeyHeight: &h},
	}
	tests := []struct {
		name, src, size string
		wantW, wantH    float64
	}{
		{"natural size of the old file", old, `"width":800,"height":600`, 1200, 400},
		{"banner crop", old, `"width":800,"height":200`, 800, 200},
		{"scaled down", old, `"width":400,"height":300`, 400, 300},
		{"current key", current, `"width":600,"height":200`, 600, 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := content.Entry{Body: json.RawMessage(`[{"_type":"image","src":"/media/` + tt.src + `",` + tt.size + `},` +
				`{"_type":"gallery","images":[{"src":"/media/` + tt.src + `",` + tt.size + `}]}]`)}
			applyMediaText(&entry, texts, testSite)
			var blocks []struct {
				Width, Height float64
				Images        []struct{ Width, Height float64 }
			}
			if err := json.Unmarshal(entry.Body, &blocks); err != nil {
				t.Fatal(err)
			}
			image, gallery := blocks[0], blocks[1].Images[0]
			if image.Width != tt.wantW || image.Height != tt.wantH || gallery.Width != tt.wantW || gallery.Height != tt.wantH {
				t.Fatalf("body = %s, want %v×%v on the image and the gallery image", entry.Body, tt.wantW, tt.wantH)
			}
		})
	}
}

package content

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
	"testing"
	"unicode"
)

func FuzzValidateBody(f *testing.F) {
	for _, seed := range []string{
		`[]`,
		`[{"_type":"block","children":[{"_type":"span","text":"hello","marks":["strong"]}],"markDefs":[]}]`,
		`[{"_type":"button","text":"Go","href":"/start/"}]`,
		`[{"_type":"image","src":"/media/2026/01/a.jpg","alt":"","width":10,"height":10}]`,
		`[{"_type":"video","url":"https://video.example/embed/1","title":"Video"}]`,
		`[{"_type":"sectionHero","heading":"Welcome","buttons":[{"text":"Go","href":"/go/"}],"image":{"src":"/media/a.jpg","alt":"A","width":10,"height":10}}]`,
		`[{"_type":"sectionColumns","columns":[{"blocks":[{"_type":"block","children":[{"text":"one"}]}]},{"blocks":[{"_type":"divider"}]}]}]`,
		`[{"_type":"button","text":"Bad","href":"javascript:alert(1)"}]`,
		`[{"_type":"image","src":"https://evil.example/x.jpg","alt":"","width":1,"height":1}]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		var blocks []map[string]any
		if err := json.Unmarshal([]byte(raw), &blocks); err != nil || blocks == nil {
			return
		}
		if err := validateBody(blocks); err != nil {
			return
		}
		if err := validateBody(blocks); err != nil {
			t.Fatalf("accepted body failed validation again: %v", err)
		}
		if len(blocks) > MaxBodyBlocks {
			t.Fatalf("accepted %d top-level blocks, cap %d", len(blocks), MaxBodyBlocks)
		}
		for i, block := range blocks {
			fuzzCheckBodyBlock(t, block, fmt.Sprintf("body[%d]", i))
		}
	})
}

func fuzzCheckBodyBlock(t *testing.T, block map[string]any, path string) {
	t.Helper()
	typ, _ := block["_type"].(string)
	switch typ {
	case "button":
		fuzzCheckTarget(t, block["href"], path+".href")
	case "video":
		raw, _ := block["url"].(string)
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.ContainsFunc(raw, unicode.IsSpace) {
			t.Fatalf("%s accepted unsafe video URL %q", path+".url", raw)
		}
	case "image":
		fuzzCheckImage(t, block, path)
	case "gallery":
		for i, raw := range objects(block["images"]) {
			fuzzCheckImage(t, raw, fmt.Sprintf("%s.images[%d]", path, i))
		}
	case "sectionHero":
		if img, ok := block["image"].(map[string]any); ok {
			fuzzCheckImage(t, img, path+".image")
		}
		for i, button := range objects(block["buttons"]) {
			fuzzCheckTarget(t, button["href"], fmt.Sprintf("%s.buttons[%d].href", path, i))
		}
	case "sectionCards":
		for i, card := range objects(block["cards"]) {
			at := fmt.Sprintf("%s.cards[%d]", path, i)
			if img, ok := card["image"].(map[string]any); ok {
				fuzzCheckImage(t, img, at+".image")
			}
			if _, present := card["href"]; present {
				fuzzCheckTarget(t, card["href"], at+".href")
			}
		}
	case "sectionCta":
		if button, ok := block["button"].(map[string]any); ok {
			fuzzCheckTarget(t, button["href"], path+".button.href")
		}
	case "sectionQuote":
		if img, ok := block["photo"].(map[string]any); ok {
			fuzzCheckImage(t, img, path+".photo")
		}
	case "sectionLogos":
		for i, logo := range objects(block["logos"]) {
			at := fmt.Sprintf("%s.logos[%d]", path, i)
			fuzzCheckImage(t, logo, at)
			if _, present := logo["href"]; present {
				fuzzCheckTarget(t, logo["href"], at+".href")
			}
		}
	case "sectionColumns":
		for i, column := range objects(block["columns"]) {
			blocks, _ := column["blocks"].([]any)
			for j, raw := range blocks {
				child, _ := raw.(map[string]any)
				fuzzCheckBodyBlock(t, child, fmt.Sprintf("%s.columns[%d].blocks[%d]", path, i, j))
			}
		}
	case "sectionFaq":
		for i, item := range objects(block["items"]) {
			answer, _ := item["answer"].([]any)
			for j, raw := range answer {
				child, _ := raw.(map[string]any)
				fuzzCheckBodyBlock(t, child, fmt.Sprintf("%s.items[%d].answer[%d]", path, i, j))
			}
		}
	}
}

func fuzzCheckTarget(t *testing.T, raw any, path string) {
	t.Helper()
	target, _ := raw.(string)
	if !fuzzBrowserSafeTarget(target) {
		t.Fatalf("%s accepted unsafe target %q", path, target)
	}
}

func fuzzBrowserSafeTarget(target string) bool {
	if strings.ContainsFunc(target, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return false
	}
	if strings.HasPrefix(target, "/") {
		return !strings.HasPrefix(target, "//") && !strings.HasPrefix(target, `/\`)
	}
	u, err := url.Parse(target)
	return err == nil && u.Host != "" && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https"))
}

func fuzzCheckImage(t *testing.T, img map[string]any, path string) {
	t.Helper()
	src, _ := img["src"].(string)
	if !strings.HasPrefix(src, "/media/") || strings.ContainsAny(src, "?#%\\") {
		t.Fatalf("%s accepted unsafe image src %q", path+".src", src)
	}
	for _, seg := range strings.Split(src, "/") {
		if seg == "." || seg == ".." {
			t.Fatalf("%s accepted image src with dot segment %q", path+".src", src)
		}
	}
	for _, key := range []string{"width", "height"} {
		n, _ := img[key].(float64)
		if n <= 0 || math.Trunc(n) != n {
			t.Fatalf("%s accepted invalid image %s %v", path, key, img[key])
		}
	}
}

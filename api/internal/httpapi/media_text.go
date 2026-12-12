package httpapi

import (
	"context"
	"encoding/json"
	"strings"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
)

const mediaURLPrefix = "/media/"

// resolveEntryMedia fills empty embedded image text from the media library
// for each entry's language, and adds each image's blurhash, dominant colour
// and focal point. All images in one language are loaded in a single ANY
// query, so the cost does not grow with the number of images.
func resolveEntryMedia(ctx context.Context, store *media.Store, entries []content.Entry, lang string, langs []content.Language) error {
	if store == nil {
		return nil
	}
	defaultLangs := make(map[string]bool, len(langs))
	for _, language := range langs {
		defaultLangs[language.Code] = language.IsDefault
	}
	keysByLang := map[string]map[string]bool{}
	for _, entry := range entries {
		entryLang := lang
		if entryLang == "" {
			entryLang = entry.Lang
		}
		keys := entryMediaKeys(entry)
		if len(keys) == 0 {
			continue
		}
		if keysByLang[entryLang] == nil {
			keysByLang[entryLang] = map[string]bool{}
		}
		for _, key := range keys {
			keysByLang[entryLang][key] = true
		}
	}
	textsByLang := make(map[string]map[string]media.Text, len(keysByLang))
	for entryLang, keySet := range keysByLang {
		keys := make([]string, 0, len(keySet))
		for key := range keySet {
			keys = append(keys, key)
		}
		texts, err := store.TextsForStorageKeys(ctx, keys, entryLang, defaultLangs[entryLang])
		if err != nil {
			return err
		}
		textsByLang[entryLang] = texts
	}
	for i := range entries {
		entryLang := lang
		if entryLang == "" {
			entryLang = entries[i].Lang
		}
		applyMediaText(&entries[i], textsByLang[entryLang])
	}
	return nil
}

// entryMediaKeys returns the storage key of every /media/ link in an entry:
// images and galleries, mark definitions, buttons and the share image.
func entryMediaKeys(entry content.Entry) []string {
	seen := map[string]bool{}
	keys := []string{}
	collect := func(s string) (string, bool) {
		if key, ok := media.RefKey(s); ok && !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
		return s, false
	}
	for _, raw := range []json.RawMessage{entry.Body, entry.SEO} {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			media.EachString(v, collect)
		}
	}
	return keys
}

// applyMediaText fills an entry's images from the library and points every
// link to a replaced file, in the body and the share image, at its current
// key.
func applyMediaText(entry *content.Entry, texts map[string]media.Text) {
	if len(texts) == 0 {
		return
	}
	current := func(key string) (string, bool) {
		text, ok := texts[key]
		return text.Key, ok && text.Key != ""
	}
	rewrite := func(s string) (string, bool) { return media.CurrentRef(s, media.RefKey, current) }
	var seo any
	if json.Unmarshal(entry.SEO, &seo) == nil && media.EachString(seo, rewrite) {
		if out, err := json.Marshal(seo); err == nil {
			entry.SEO = out
		}
	}
	var blocks []map[string]any
	if err := json.Unmarshal(entry.Body, &blocks); err != nil {
		return
	}
	changed := false
	for _, block := range blocks {
		switch block["_type"] {
		case "image":
			changed = applyImageText(block, texts) || changed
		case "gallery":
			images, _ := block["images"].([]any)
			for _, image := range images {
				if image, ok := image.(map[string]any); ok {
					changed = applyImageSize(image, texts) || changed
				}
			}
		}
	}
	// Images take their size from the library first, keyed by the src the
	// entry saved, so links are rewritten last.
	for _, block := range blocks {
		changed = media.EachString(block, rewrite) || changed
	}
	if !changed {
		return
	}
	out, err := json.Marshal(blocks)
	if err == nil {
		entry.Body = out
	}
}

// applyImageSize gives an image the current file's width and height, which
// change when the file is replaced.
func applyImageSize(image map[string]any, texts map[string]media.Text) bool {
	src, _ := image["src"].(string)
	key, ok := media.RefKey(src)
	if !ok {
		return false
	}
	text, ok := texts[key]
	if !ok || text.Width == nil || text.Height == nil {
		return false
	}
	w, h := float64(*text.Width), float64(*text.Height)
	if image["width"] == w && image["height"] == h {
		return false
	}
	image["width"], image["height"] = w, h
	return true
}

func applyImageText(block map[string]any, texts map[string]media.Text) bool {
	src, _ := block["src"].(string)
	key, ok := strings.CutPrefix(src, mediaURLPrefix)
	if !ok {
		return false
	}
	text, ok := texts[key]
	if !ok {
		return false
	}
	changed := applyImageSize(block, texts)
	alt, _ := block["alt"].(string)
	if alt == "" && block["decorative"] != true && text.Alt != "" {
		block["alt"] = text.Alt
		changed = true
	}
	caption, _ := block["caption"].(string)
	if caption == "" && text.Caption != "" {
		block["caption"] = text.Caption
		changed = true
	}
	if text.Blurhash != "" {
		block["blurhash"] = text.Blurhash
		changed = true
	}
	if text.DominantColor != "" {
		block["dominant_color"] = text.DominantColor
		changed = true
	}
	if text.FocalX != nil && text.FocalY != nil {
		block["focal_x"] = *text.FocalX
		block["focal_y"] = *text.FocalY
		changed = true
	}
	return changed
}

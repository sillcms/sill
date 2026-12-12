package httpapi

import (
	"context"
	"encoding/json"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
)

// resolveEntryMedia fills empty embedded image text from the media library
// for each entry's language, and adds each image's blurhash, dominant colour
// and focal point. All images in one language are loaded in a single ANY
// query, so the cost does not grow with the number of images. site is the
// configured SITE_URL: links to stored files on that host count as well as
// site-relative ones.
func resolveEntryMedia(ctx context.Context, store *media.Store, entries []content.Entry, lang string, langs []content.Language, site string) error {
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
		keys := entryMediaKeys(entry, site)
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
		applyMediaText(&entries[i], textsByLang[entryLang], site)
	}
	return nil
}

// entryMediaKeys returns the storage key of every link to a stored file in an
// entry: images and galleries, mark definitions, buttons and the share image.
func entryMediaKeys(entry content.Entry, site string) []string {
	seen := map[string]bool{}
	keys := []string{}
	collect := func(s string) (string, bool) {
		if key, ok := media.RefKey(s, site); ok && !seen[key] {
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
func applyMediaText(entry *content.Entry, texts map[string]media.Text, site string) {
	if len(texts) == 0 {
		return
	}
	current := func(key string) (string, bool) {
		text, ok := texts[key]
		return text.Key, ok && text.Key != ""
	}
	keyOf := media.SiteRefKey(site)
	rewrite := func(s string) (string, bool) { return media.CurrentRef(s, keyOf, current) }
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
			changed = applyImageText(block, texts, keyOf) || changed
		case "gallery":
			images, _ := block["images"].([]any)
			for _, image := range images {
				if image, ok := image.(map[string]any); ok {
					changed = applyImageSize(image, texts, keyOf) || changed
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

// applyImageSize gives an image that links an earlier file of a replaced item
// the current file's width and height, but only when its saved size is the
// earlier file's natural size, the size the picker inserted. Any other saved
// size is the editor's crop or scale and stays.
func applyImageSize(image map[string]any, texts map[string]media.Text, keyOf func(string) (string, bool)) bool {
	src, _ := image["src"].(string)
	key, ok := keyOf(src)
	if !ok {
		return false
	}
	text, ok := texts[key]
	if !ok || key == text.Key || text.Width == nil || text.Height == nil || text.KeyWidth == nil || text.KeyHeight == nil {
		return false
	}
	if image["width"] != float64(*text.KeyWidth) || image["height"] != float64(*text.KeyHeight) {
		return false
	}
	image["width"], image["height"] = float64(*text.Width), float64(*text.Height)
	return true
}

func applyImageText(block map[string]any, texts map[string]media.Text, keyOf func(string) (string, bool)) bool {
	src, _ := block["src"].(string)
	key, ok := keyOf(src)
	if !ok {
		return false
	}
	text, ok := texts[key]
	if !ok {
		return false
	}
	changed := applyImageSize(block, texts, keyOf)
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

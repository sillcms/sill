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

func entryMediaKeys(entry content.Entry) []string {
	var blocks []map[string]any
	if err := json.Unmarshal(entry.Body, &blocks); err != nil {
		return nil
	}
	seen := map[string]bool{}
	keys := []string{}
	for _, block := range blocks {
		if block["_type"] != "image" {
			continue
		}
		src, _ := block["src"].(string)
		key, ok := strings.CutPrefix(src, mediaURLPrefix)
		if !ok || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	return keys
}

func applyMediaText(entry *content.Entry, texts map[string]media.Text) {
	if len(texts) == 0 {
		return
	}
	var blocks []map[string]any
	if err := json.Unmarshal(entry.Body, &blocks); err != nil {
		return
	}
	changed := false
	for _, block := range blocks {
		if block["_type"] != "image" {
			continue
		}
		src, _ := block["src"].(string)
		key, ok := strings.CutPrefix(src, mediaURLPrefix)
		if !ok {
			continue
		}
		text, ok := texts[key]
		if !ok {
			continue
		}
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
		if text.Width > 0 && text.Height > 0 {
			block["width"] = text.Width
			block["height"] = text.Height
			changed = true
		}
		if text.Version != "" {
			block["version"] = text.Version
			changed = true
		}
		if text.FocalX != nil && text.FocalY != nil {
			block["focal_x"] = *text.FocalX
			block["focal_y"] = *text.FocalY
			changed = true
		}
	}
	if !changed {
		return
	}
	out, err := json.Marshal(blocks)
	if err == nil {
		entry.Body = out
	}
}

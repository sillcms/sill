package exports

import (
	"context"
	"encoding/json"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
)

// entryMediaTexts loads library alt text and captions for the images in one
// page of entries. Each language needs one query because translations are
// language-specific.
func (w *Worker) entryMediaTexts(ctx context.Context, entries []content.Entry, defaultLangs map[string]bool) (map[string]map[string]media.Text, error) {
	keysByLang := map[string]map[string]bool{}
	for _, entry := range entries {
		for _, key := range bodyImageKeys(entry.Body, w.siteURL) {
			if keysByLang[entry.Lang] == nil {
				keysByLang[entry.Lang] = map[string]bool{}
			}
			keysByLang[entry.Lang][key] = true
		}
	}
	textsByLang := make(map[string]map[string]media.Text, len(keysByLang))
	for lang, keySet := range keysByLang {
		keys := make([]string, 0, len(keySet))
		for key := range keySet {
			keys = append(keys, key)
		}
		rows, err := w.pool.Query(ctx, `SELECT m.storage_key,COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption)
			FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$2 AND NOT $3
			WHERE m.status='live' AND m.storage_key = ANY($1::text[])`, keys, lang, defaultLangs[lang])
		if err != nil {
			return nil, err
		}
		texts := make(map[string]media.Text, len(keys))
		for rows.Next() {
			var key string
			var text media.Text
			if err := rows.Scan(&key, &text.Alt, &text.Caption); err != nil {
				rows.Close()
				return nil, err
			}
			text.Lang = lang
			texts[key] = text
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		textsByLang[lang] = texts
	}
	return textsByLang, nil
}

func (w *Worker) defaultLanguages(ctx context.Context) (map[string]bool, error) {
	rows, err := w.pool.Query(ctx, `SELECT code, is_default FROM languages`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var code string
		var isDefault bool
		if err := rows.Scan(&code, &isDefault); err != nil {
			return nil, err
		}
		out[code] = isDefault
	}
	return out, rows.Err()
}

func bodyImageKeys(raw json.RawMessage, site string) []string {
	var blocks []ptBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil
	}
	var keys []string
	add := func(images []ptImage) {
		for _, img := range images {
			if key, ok := mediaReferenceKey(img.Src, site); ok {
				keys = append(keys, key)
			}
		}
	}
	for _, block := range blocks {
		switch block.Type {
		case "image":
			add([]ptImage{block.ptImage})
		case "gallery":
			add(block.Images)
		}
	}
	return keys
}

// resolveBodyMediaText fills empty embedded image text from the media library,
// keeping an explicitly decorative image's alt empty.
func resolveBodyMediaText(raw json.RawMessage, texts map[string]media.Text, site string) json.RawMessage {
	if len(texts) == 0 {
		return raw
	}
	var blocks []map[string]any
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return raw
	}
	changed := false
	for _, block := range blocks {
		switch block["_type"] {
		case "image":
			changed = applyImageMediaText(block, texts, site) || changed
		case "gallery":
			images, ok := block["images"].([]any)
			if !ok {
				continue
			}
			for _, rawImage := range images {
				image, ok := rawImage.(map[string]any)
				if ok {
					changed = applyImageMediaText(image, texts, site) || changed
				}
			}
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(blocks)
	if err != nil {
		return raw
	}
	return out
}

func applyImageMediaText(image map[string]any, texts map[string]media.Text, site string) bool {
	src, _ := image["src"].(string)
	key, ok := mediaReferenceKey(src, site)
	if !ok {
		return false
	}
	text, ok := texts[key]
	if !ok {
		return false
	}
	changed := false
	alt, _ := image["alt"].(string)
	if alt == "" && image["decorative"] != true && text.Alt != "" {
		image["alt"] = text.Alt
		changed = true
	}
	caption, _ := image["caption"].(string)
	if caption == "" && text.Caption != "" {
		image["caption"] = text.Caption
		changed = true
	}
	return changed
}

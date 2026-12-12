package media

import (
	"context"
	"net/url"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// URLPrefix starts every site-relative link to a stored file.
const URLPrefix = "/media/"

// KeyID returns the media id a storage key names. Both the key an upload
// writes and every key a replace writes after it name the same id, so callers
// match a reference to its media row by this id, never by the exact key.
func KeyID(key string) (uuid.UUID, bool) {
	return FileID(path.Base(key))
}

// RefKey returns the storage key a link to a stored file names, without its
// query or fragment: a site-relative /media/ path, or an http(s) URL on the
// host of site, the configured SITE_URL. A link to any other host is not a
// stored file of this site, so it is never matched or rewritten.
func RefKey(ref, site string) (string, bool) {
	key, ok := strings.CutPrefix(ref, URLPrefix)
	if !ok {
		u, err := url.Parse(ref)
		if err != nil || u.Host == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
			return "", false
		}
		base, err := url.Parse(site)
		if err != nil || base.Host == "" || !strings.EqualFold(u.Host, base.Host) {
			return "", false
		}
		if key, ok = strings.CutPrefix(u.Path, URLPrefix); !ok {
			return "", false
		}
	}
	if i := strings.IndexAny(key, "?#"); i >= 0 {
		key = key[:i]
	}
	return key, key != ""
}

// SiteRefKey returns RefKey for one site, in the shape CurrentRef takes.
func SiteRefKey(site string) func(string) (string, bool) {
	return func(ref string) (string, bool) { return RefKey(ref, site) }
}

// EachString calls fn with every string in a decoded JSON value: block
// fields, mark definitions, buttons and gallery images alike. A string fn
// changes is stored back, and EachString reports whether any changed.
func EachString(v any, fn func(string) (string, bool)) bool {
	changed := false
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			if s, ok := child.(string); ok {
				if next, ok := fn(s); ok && next != s {
					v[k] = next
					changed = true
				}
				continue
			}
			changed = EachString(child, fn) || changed
		}
	case []any:
		for i, child := range v {
			if s, ok := child.(string); ok {
				if next, ok := fn(s); ok && next != s {
					v[i] = next
					changed = true
				}
				continue
			}
			changed = EachString(child, fn) || changed
		}
	}
	return changed
}

// CurrentRef rewrites ref, a link whose storage key keyOf finds, to the key
// current holds for the same media id. It leaves the rest of the link (site,
// query, fragment) as it was.
func CurrentRef(ref string, keyOf func(string) (string, bool), current func(string) (string, bool)) (string, bool) {
	key, ok := keyOf(ref)
	if !ok {
		return ref, false
	}
	now, ok := current(key)
	if !ok || now == key {
		return ref, false
	}
	return strings.Replace(ref, URLPrefix+key, URLPrefix+now, 1), true
}

// Querier is the part of a pool or transaction the batch loaders use.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LoadTexts loads the effective text, current key, dimensions and image
// placeholder for many storage keys in one query. Each key finds its row by
// the media id in its name, so a key an entry saved before a replace maps to
// the file's current key in Text.Key. Default-language text comes from the
// media row; translations exist only for non-default languages.
func LoadTexts(ctx context.Context, q Querier, keys []string, lang string, defaultLang bool) (map[string]Text, error) {
	out := make(map[string]Text, len(keys))
	keysByID := map[uuid.UUID][]string{}
	ids := []uuid.UUID{}
	for _, key := range keys {
		if id, ok := KeyID(key); ok {
			if keysByID[id] == nil {
				ids = append(ids, id)
			}
			keysByID[id] = append(keysByID[id], key)
		}
	}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT m.id,m.storage_key,COALESCE(mt.alt,m.alt),COALESCE(mt.caption,m.caption),
		COALESCE(m.blurhash,''),COALESCE(m.dominant_color,''),m.focal_x,m.focal_y,m.width,m.height
		FROM media m LEFT JOIN media_translations mt ON mt.media_id=m.id AND mt.lang=$2 AND NOT $3
		WHERE m.status='live' AND (m.storage_key = ANY($1::text[]) OR m.id = ANY($4::uuid[]))`, keys, lang, defaultLang, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var text Text
		if err := rows.Scan(&id, &text.Key, &text.Alt, &text.Caption, &text.Blurhash, &text.DominantColor, &text.FocalX, &text.FocalY, &text.Width, &text.Height); err != nil {
			return nil, err
		}
		text.Lang = lang
		text.KeyWidth, text.KeyHeight = text.Width, text.Height
		out[text.Key] = text
		for _, key := range keysByID[id] {
			keyText := text
			if key != text.Key {
				keyText.KeyWidth, keyText.KeyHeight = nil, nil
			}
			out[key] = keyText
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, pastKeySizes(ctx, q, out)
}

// pastKeySizes sets KeyWidth and KeyHeight for each key that names an earlier
// file of a replaced item, from the size media_past_keys kept for it.
func pastKeySizes(ctx context.Context, q Querier, out map[string]Text) error {
	past := []string{}
	for key, text := range out {
		if key != text.Key {
			past = append(past, key)
		}
	}
	if len(past) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT storage_key,width,height FROM media_past_keys WHERE storage_key = ANY($1::text[])`, past)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var width, height *int
		if err := rows.Scan(&key, &width, &height); err != nil {
			return err
		}
		text := out[key]
		text.KeyWidth, text.KeyHeight = width, height
		out[key] = text
	}
	return rows.Err()
}

package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/logging"
	"gocms/api/internal/themes"
)

// ThemeSettings is the chosen theme and the option values of every theme, so
// that a theme gets its own back when it is chosen again.
type ThemeSettings struct {
	// Key is nil while no theme is chosen; the SITE_THEME variable then decides.
	Key *string `json:"key"`
	// Options holds a colour, a text or the id of an image per theme and option.
	Options map[string]map[string]string `json:"options"`
}

// PublicTheme is what the renderer needs of the chosen theme. An option's
// value is a string, or a ThemeImage for an image.
type PublicTheme struct {
	Key     string         `json:"key"`
	Options map[string]any `json:"options"`
}

// ThemeImage is an image chosen for a theme. Width and Height are nil when the
// library does not know them. Version is the first 8 hex characters of the
// file's sha256.
type ThemeImage struct {
	URL     string `json:"url"`
	Width   *int   `json:"width,omitempty"`
	Height  *int   `json:"height,omitempty"`
	Version string `json:"version"`
}

const themeField = "theme.key"

func unknownTheme(key, field string) error {
	return ValidationError{Msg: fmt.Sprintf("there is no theme %q in this version of the site", key), Field: field}
}

func themeOptionField(theme, option string) string {
	return "theme.options." + theme + "." + option
}

// normalizeThemeOptions checks one theme's values and returns those that are
// set. It does not look an image up.
func normalizeThemeOptions(key string, values map[string]string) (map[string]string, error) {
	theme, ok := themes.Find(key)
	if !ok {
		return nil, unknownTheme(key, "theme.options")
	}
	out := map[string]string{}
	for _, option := range slices.Sorted(maps.Keys(values)) {
		value, err := theme.Normalize(option, values[option])
		if invalid, ok := errors.AsType[themes.ValidationError](err); ok {
			return nil, ValidationError{Msg: invalid.Msg, Field: themeOptionField(key, option)}
		}
		if err != nil {
			return nil, err
		}
		if value != "" {
			out[option] = value
		}
	}
	return out, nil
}

func (in *ThemeSettings) normalize() error {
	for _, key := range slices.Sorted(maps.Keys(in.Options)) {
		values, err := normalizeThemeOptions(key, in.Options[key])
		if err != nil {
			return err
		}
		in.Options[key] = values
	}
	return nil
}

// themeImage returns the image an option names. The error is a ValidationError
// for field when value is not a live image.
func themeImage(ctx context.Context, q querier, value, field string) (uuid.UUID, ThemeImage, error) {
	invalid := ValidationError{Msg: "choose an image from the media library", Field: field}
	id, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil, ThemeImage{}, invalid
	}
	var img ThemeImage
	err = q.QueryRow(ctx, `SELECT '/media/' || storage_key, width, height, left(sha256, 8) FROM media
		WHERE id = $1 AND status = 'live' AND mime LIKE 'image/%'`, id).Scan(&img.URL, &img.Width, &img.Height, &img.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ThemeImage{}, invalid
	}
	return id, img, err
}

// putTheme saves the choice and replaces the options of the themes in
// in.Options; those of every other theme stay. The caller holds the settings row.
func putTheme(ctx context.Context, tx pgx.Tx, in ThemeSettings) error {
	if in.Key != nil {
		if _, ok := themes.Find(*in.Key); !ok {
			// A client that saves the settings as it read them may keep a theme
			// that left the code; only choosing one is refused.
			var stored *string
			if err := tx.QueryRow(ctx, `SELECT theme FROM site_settings`).Scan(&stored); err != nil {
				return err
			}
			if stored == nil || *stored != *in.Key {
				return unknownTheme(*in.Key, themeField)
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE site_settings SET theme = $1`, in.Key); err != nil {
		return err
	}
	if err := lockThemeImagesTx(ctx, tx, in.Options); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(in.Options)) {
		if _, err := tx.Exec(ctx, `DELETE FROM theme_options WHERE theme = $1`, key); err != nil {
			return err
		}
		theme, _ := themes.Find(key)
		for _, option := range slices.Sorted(maps.Keys(in.Options[key])) {
			value := in.Options[key][option]
			var media *uuid.UUID
			if o, _ := theme.Option(option); o.Type == themes.Image {
				id, _, err := themeImage(ctx, tx, value, themeOptionField(key, option))
				if err != nil {
					return err
				}
				media, value = &id, ""
			}
			if _, err := tx.Exec(ctx, `INSERT INTO theme_options (theme, option, value, media_id) VALUES ($1, $2, $3, $4)`,
				key, option, value, media); err != nil {
				return err
			}
		}
	}
	return nil
}

// lockThemeImagesTx locks the images that the options name now and those they are
// about to name. It comes before the first change to an option: deleting a file
// locks the file and then the options that name it.
func lockThemeImagesTx(ctx context.Context, tx pgx.Tx, options map[string]map[string]string) error {
	ids := []uuid.UUID{}
	for key, values := range options {
		theme, _ := themes.Find(key)
		for option, value := range values {
			if o, _ := theme.Option(option); o.Type != themes.Image {
				continue
			}
			if id, err := uuid.Parse(value); err == nil {
				ids = append(ids, id)
			}
		}
	}
	_, err := tx.Exec(ctx, `SELECT 1 FROM media WHERE id = ANY($1)
			OR id IN (SELECT media_id FROM theme_options WHERE theme = ANY($2))
		ORDER BY id FOR SHARE`, ids, slices.Collect(maps.Keys(options)))
	return err
}

// PreviewTheme checks a choice as Put does and returns the theme the site would
// get from it. It saves nothing.
func (s *Store) PreviewTheme(ctx context.Context, key string, values map[string]string) (PublicTheme, error) {
	theme, ok := themes.Find(key)
	if !ok {
		return PublicTheme{}, unknownTheme(key, themeField)
	}
	values, err := normalizeThemeOptions(key, values)
	if err != nil {
		return PublicTheme{}, err
	}
	out := PublicTheme{Key: key, Options: map[string]any{}}
	for option, value := range values {
		if o, _ := theme.Option(option); o.Type != themes.Image {
			out.Options[option] = value
			continue
		}
		_, img, err := themeImage(ctx, s.pool, value, themeOptionField(key, option))
		if err != nil {
			return PublicTheme{}, err
		}
		out.Options[option] = img
	}
	return out, nil
}

// storedThemeOptions selects every theme's stored values as one object.
const storedThemeOptions = `COALESCE((SELECT jsonb_object_agg(t.theme, t.options) FROM (
	SELECT theme, jsonb_object_agg(option, COALESCE(media_id::text, value)) AS options FROM theme_options GROUP BY theme) t), '{}')`

// publicThemeOptions selects the values of theme s.theme as PublicTheme holds
// them, or those of theme $2 when s.theme is not one of $1. An image that is not
// live is left out.
const publicThemeOptions = `COALESCE((SELECT jsonb_object_agg(o.option, CASE WHEN o.media_id IS NULL THEN to_jsonb(o.value)
		ELSE jsonb_strip_nulls(jsonb_build_object('url', '/media/' || f.storage_key, 'width', f.width, 'height', f.height, 'version', left(f.sha256, 8))) END)
	FROM theme_options o LEFT JOIN media f ON f.id = o.media_id AND f.status = 'live'
	WHERE o.theme = CASE WHEN s.theme = ANY($1) THEN s.theme ELSE $2 END AND (o.media_id IS NULL OR f.id IS NOT NULL)), '{}')`

func themeKeys() []string {
	keys := []string{}
	for _, theme := range themes.All() {
		keys = append(keys, theme.Key)
	}
	return keys
}

// declaredOptions leaves out the values of options the theme no longer has.
func declaredOptions[V any](key string, values map[string]V) map[string]V {
	theme, _ := themes.Find(key)
	out := map[string]V{}
	for option, value := range values {
		if _, ok := theme.Option(option); ok {
			out[option] = value
		}
	}
	return out
}

// publicTheme is the theme the renderer draws with, or nil while none is
// chosen. A chosen theme that left the code gives way to themes.Fallback.
func (s *Store) publicTheme(ctx context.Context, chosen *string, options map[string]any) *PublicTheme {
	if chosen == nil {
		return nil
	}
	key := *chosen
	if _, ok := themes.Find(key); !ok {
		s.themeMissingWarned.Do(func() {
			logging.FromContext(ctx).WarnContext(ctx, "the chosen theme is not in this version of the site; the fallback theme is used",
				"event", "settings.theme_missing", "theme", key, "fallback", themes.Fallback, "known", strings.Join(themeKeys(), ","))
		})
		key = themes.Fallback
	}
	return &PublicTheme{Key: key, Options: declaredOptions(key, options)}
}

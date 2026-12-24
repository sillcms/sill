package entryviews

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
)

const maxQueryRunes = 200

var langRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

// ColumnIDs are the columns every entries list has, besides the title.
var ColumnIDs = []string{"stage", "author", "note", "by", "updated", "tags", "categories", "lang", "published"}

// columnIDsFor is ColumnIDs plus the custom fields of type typ, by key.
func columnIDsFor(m *model.Model, typ string) []string {
	ids := slices.Clone(ColumnIDs)
	t, _ := m.Type(typ)
	for _, f := range t.Fields {
		ids = append(ids, f.Key)
	}
	return ids
}

// Column is one list column: which it is and whether it shows.
type Column struct {
	ID    string `json:"id"`
	Shown bool   `json:"shown"`
}

// Config is what a view remembers about the entries list. A filter that is
// not set stays out of the stored JSON. Opening a view only fills the list's
// ordinary query, so the list's own authorization and language rules still
// decide what the caller sees.
type Config struct {
	Type     string     `json:"type,omitempty"`
	Lang     string     `json:"lang,omitempty"`
	Status   string     `json:"status,omitempty"`
	Author   *uuid.UUID `json:"author,omitempty"`
	Tag      *uuid.UUID `json:"tag,omitempty"`
	Category *uuid.UUID `json:"category,omitempty"`
	Q        string     `json:"q,omitempty"`
	Sort     string     `json:"sort,omitempty"`
	Columns  []Column   `json:"columns,omitempty"`
}

// UnmarshalJSON takes a column only as {"id": string, "shown": bool}: both
// keys present, neither null, nothing else. A missing shown must not quietly
// become a hidden column.
func (c *Column) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil || raw == nil {
		return errors.New("a column must be an object")
	}
	id, okID := raw["id"]
	shown, okShown := raw["shown"]
	if len(raw) != 2 || !okID || !okShown {
		return errors.New(`a column must have exactly the keys "id" and "shown"`)
	}
	var out struct {
		ID    *string `json:"id"`
		Shown *bool   `json:"shown"`
	}
	if json.Unmarshal(id, &out.ID) != nil || out.ID == nil || json.Unmarshal(shown, &out.Shown) != nil || out.Shown == nil {
		return errors.New("a column id must be a string and shown a boolean")
	}
	c.ID, c.Shown = *out.ID, *out.Shown
	return nil
}

func invalid(field, format string, args ...any) error {
	return ValidationError{Msg: fmt.Sprintf(format, args...), Field: field}
}

// validateColumns checks a column list of type typ: known ids, each at most
// once.
func validateColumns(m *model.Model, typ string, cols []Column, field string) error {
	known := columnIDsFor(m, typ)
	seen := make(map[string]bool, len(cols))
	for _, c := range cols {
		if !slices.Contains(known, c.ID) {
			return invalid(field, "unknown column %q", c.ID)
		}
		if seen[c.ID] {
			return invalid(field, "column %q is listed twice", c.ID)
		}
		seen[c.ID] = true
	}
	return nil
}

var configKeys = []string{"type", "lang", "status", "author", "tag", "category", "q", "sort", "columns"}

// ParseConfig decodes a config strictly and checks every value against the
// content model, so a view is stored only with a configuration the list can
// open as written.
func ParseConfig(raw json.RawMessage, m *model.Model) (Config, error) {
	var c Config
	if len(raw) > maxConfigBytes {
		return c, invalid("config", "config must be at most %d bytes", maxConfigBytes)
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
		return c, invalid("config", "config must be a JSON object")
	}
	// A null filter would decode as an absent one; refuse it so what is
	// stored is exactly what was sent.
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return c, invalid("config", "config must be a JSON object")
	}
	for k, v := range keys {
		// encoding/json matches keys case-insensitively; stored keys must be
		// exactly the declared names.
		if !slices.Contains(configKeys, k) {
			return Config{}, invalid("config", "config must be a JSON object of known filters: type, lang, status, author, tag, category, q, sort and columns")
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return c, invalid("config."+k, "%s must not be null; leave it out instead", k)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.More() {
		return Config{}, invalid("config", "config must be a JSON object of known filters: type, lang, status, author, tag, category, q, sort and columns")
	}
	if _, ok := m.Type(c.Type); c.Type != "" && !ok {
		return Config{}, invalid("config.type", "type must be one of %s", strings.Join(m.TypeKeys(), ", "))
	}
	if c.Lang != "" && (len(c.Lang) > 35 || !langRe.MatchString(c.Lang)) {
		return Config{}, invalid("config.lang", "lang must be a language code such as en or he")
	}
	if c.Status != "" && !content.ValidStatus(c.Status) {
		return Config{}, invalid("config.status", "status must be draft, scheduled, published, private or trash")
	}
	if sorts := content.ListSortsFor(m, c.Type); c.Sort != "" && !slices.Contains(sorts, c.Sort) {
		return Config{}, invalid("config.sort", "sort must be one of %v", sorts)
	}
	if utf8.RuneCountInString(c.Q) > maxQueryRunes || !utf8.ValidString(c.Q) {
		return Config{}, invalid("config.q", "q must be at most %d characters", maxQueryRunes)
	}
	if err := validateColumns(m, c.Type, c.Columns, "config.columns"); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Normalized is the config as stored: only known, valid keys.
func (c Config) Normalized() (json.RawMessage, error) {
	return json.Marshal(c)
}

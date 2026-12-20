package entryviews

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

const maxQueryRunes = 200

var langRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

// ColumnIDs are the columns of the entries list, besides the title.
var ColumnIDs = []string{"stage", "author", "note", "by", "updated", "tags", "categories", "lang", "published"}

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

func invalid(field, format string, args ...any) error {
	return ValidationError{Msg: fmt.Sprintf(format, args...), Field: field}
}

// ValidateColumns checks a column list: known ids, each at most once.
func ValidateColumns(cols []Column, field string) error {
	seen := make(map[string]bool, len(cols))
	for _, c := range cols {
		if !slices.Contains(ColumnIDs, c.ID) {
			return invalid(field, "unknown column %q", c.ID)
		}
		if seen[c.ID] {
			return invalid(field, "column %q is listed twice", c.ID)
		}
		seen[c.ID] = true
	}
	return nil
}

// ParseConfig decodes a config strictly and checks every value, so a stored
// view always holds a configuration the list can open as written.
func ParseConfig(raw json.RawMessage) (Config, error) {
	var c Config
	if len(raw) > maxConfigBytes {
		return c, invalid("config", "config must be at most %d bytes", maxConfigBytes)
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
		return c, invalid("config", "config must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.More() {
		return Config{}, invalid("config", "config must be a JSON object of known filters: type, lang, status, author, tag, category, q, sort and columns")
	}
	if c.Type != "" && c.Type != "post" && c.Type != "page" {
		return Config{}, invalid("config.type", "type must be post or page")
	}
	if c.Lang != "" && (len(c.Lang) > 35 || !langRe.MatchString(c.Lang)) {
		return Config{}, invalid("config.lang", "lang must be a language code such as en or he")
	}
	if c.Status != "" && !content.ValidStatus(c.Status) {
		return Config{}, invalid("config.status", "status must be draft, scheduled, published, private or trash")
	}
	if c.Sort != "" && !slices.Contains(content.ListSorts, c.Sort) {
		return Config{}, invalid("config.sort", "sort must be one of %v", content.ListSorts)
	}
	if utf8.RuneCountInString(c.Q) > maxQueryRunes || !utf8.ValidString(c.Q) {
		return Config{}, invalid("config.q", "q must be at most %d characters", maxQueryRunes)
	}
	if err := ValidateColumns(c.Columns, "config.columns"); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Normalized is the config as stored: only known, valid keys.
func (c Config) Normalized() (json.RawMessage, error) {
	return json.Marshal(c)
}

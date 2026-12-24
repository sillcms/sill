package content

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/google/uuid"

	"gocms/api/internal/model"
)

// ExportPage returns up to limit entries (clamped to 1..100, default 50) in
// one language, or all languages when lang is "", ordered by id and starting
// after the id given; pass uuid.Nil for the first page. Paging by the
// immutable id keeps an export from skipping or repeating entries that are
// edited while it runs.
func (s *Store) ExportPage(ctx context.Context, lang string, after uuid.UUID, limit int) ([]Entry, error) {
	if err := s.checkListFilter(ctx, ListFilter{Lang: lang}); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	list, err := CollectEntries(s.pool.Query(ctx, `SELECT `+EntryCols+` FROM entries
		WHERE ($1 = '' OR lang = $1) AND id > $2
		ORDER BY id LIMIT $3`, lang, after, limit))
	if err != nil {
		return nil, err
	}
	return s.draftFlags(ctx, s.showAll(list))
}

// ExportedEntry is one line of an entries export.
type ExportedEntry struct {
	Entry
	// AdminOnlyFields names the values in Fields that this site shows only in
	// the admin, so that an import can refuse to make one public.
	AdminOnlyFields []string `json:"admin_only_fields,omitempty"`
}

// ExportJSONL writes entries in lang, or all languages when lang is "", to w
// as one JSON object per line in id order: the format `sill entries import`
// reads. keep, when not nil, skips the entries it returns false for.
// progress, when not nil, runs after each page with the number written so
// far. It returns the number of entries written.
func (s *Store) ExportJSONL(ctx context.Context, lang string, w io.Writer, keep func(Entry) bool, progress func(written int) error) (int, error) {
	encoder := json.NewEncoder(w)
	written := 0
	for after := uuid.Nil; ; {
		batch, err := s.ExportPage(ctx, lang, after, 100)
		if err != nil {
			return written, fmt.Errorf("export entries: %w", err)
		}
		for _, e := range batch {
			if keep != nil && !keep(e) {
				continue
			}
			if err := encoder.Encode(ExportedEntry{e, s.adminOnlyKeys(e)}); err != nil {
				return written, fmt.Errorf("write export: %w", err)
			}
			written++
		}
		if progress != nil {
			if err := progress(written); err != nil {
				return written, err
			}
		}
		if len(batch) < 100 {
			return written, nil
		}
		after = batch[len(batch)-1].ID
	}
}

// adminOnlyKeys returns the keys of e's admin-only fields that have a value.
func (s *Store) adminOnlyKeys(e Entry) []string {
	t, _ := s.model.Type(e.Type)
	values, _ := model.ParseValues(e.Fields) // the store wrote them just before
	var keys []string
	for _, f := range t.Fields {
		if _, ok := values[f.Key]; ok && f.AdminOnly {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

// CheckAdminOnly refuses a value that the exporting site shows only in the
// admin and a site with the model m would show to everyone.
func (e ExportedEntry) CheckAdminOnly(m *model.Model) error {
	return checkAdminOnlyFields(m, e.Type, e.Fields, e.AdminOnlyFields)
}

func checkAdminOnlyFields(m *model.Model, typ string, fields json.RawMessage, adminOnly []string) error {
	t, _ := m.Type(typ)
	values, err := model.ParseValues(fields)
	if err != nil {
		return ValidationError{Msg: "fields must be an object", Field: "fields"}
	}
	for _, f := range t.Fields {
		if _, sent := values[f.Key]; sent && !f.AdminOnly && slices.Contains(adminOnly, f.Key) {
			return ValidationError{Field: "fields." + f.Key, Msg: "fields." + f.Key + " is admin-only on the site that made the export and public on this one: mark the field AdminOnly() here, or take the value out of the file"}
		}
	}
	return nil
}

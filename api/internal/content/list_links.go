package content

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/model"
)

// maxListedLinks is how many links of one reference field an entry list names.
const maxListedLinks = 3

// LinkedEntry is what the admin shows of an entry that a reference field links
// to. Restricted is set, and the rest left out, for one the caller may
// not open.
type LinkedEntry struct {
	Title      string `json:"title,omitempty"`
	Status     string `json:"status,omitempty"`
	Lang       string `json:"lang,omitempty"`
	Restricted bool   `json:"restricted,omitempty"`
}

// LinkedFile is what an entry list shows of the file in a media field.
type LinkedFile struct {
	Filename string `json:"filename"`
}

// LinkedEntries returns what a list or a form shows of the entries with these
// ids. One that no longer exists is missing. With author set, every entry of
// someone else is Restricted.
func (s *Store) LinkedEntries(ctx context.Context, ids []uuid.UUID, author *uuid.UUID) (map[uuid.UUID]LinkedEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, title, status, lang, $2::uuid IS NOT NULL AND author_id IS DISTINCT FROM $2
		FROM entries WHERE id = ANY($1)`, ids, author)
	if err != nil {
		return nil, err
	}
	links := map[uuid.UUID]LinkedEntry{}
	var id uuid.UUID
	var l LinkedEntry
	_, err = pgx.ForEachRow(rows, []any{&id, &l.Title, &l.Status, &l.Lang, &l.Restricted}, func() error {
		if l.Restricted {
			l = LinkedEntry{Restricted: true}
		}
		links[id] = l
		return nil
	})
	return links, err
}

// addLinks sets page's Links and Files. A list without reference or media
// fields asks the database nothing.
func (s *Store) addLinks(ctx context.Context, f ListFilter, page *EntryPage) error {
	var entries, files []uuid.UUID
	for _, e := range page.Data {
		entries = append(entries, s.fieldIDs(e, model.KindReference, maxListedLinks)...)
		if f.FileNames {
			files = append(files, s.fieldIDs(e, model.KindMedia, 1)...)
		}
	}
	if len(entries) > 0 {
		var err error
		if page.Links, err = s.LinkedEntries(ctx, entries, f.AuthorID); err != nil {
			return err
		}
	}
	if len(files) > 0 {
		rows, err := s.pool.Query(ctx, `SELECT id, filename FROM media WHERE id = ANY($1) AND status = 'live'`, files)
		if err != nil {
			return err
		}
		page.Files = map[uuid.UUID]LinkedFile{}
		var id uuid.UUID
		var file LinkedFile
		if _, err := pgx.ForEachRow(rows, []any{&id, &file.Filename}, func() error {
			page.Files[id] = file
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// fieldIDs returns the ids e's custom fields of one kind hold, at most limit
// for each field.
func (s *Store) fieldIDs(e Entry, kind model.Kind, limit int) []uuid.UUID {
	t, _ := s.model.Type(e.Type)
	values, err := model.ParseValues(e.fields)
	if err != nil {
		return nil
	}
	var ids []uuid.UUID
	for _, f := range t.Fields {
		if f.Kind == kind {
			held := f.IDs(values)
			ids = append(ids, held[:min(len(held), limit)]...)
		}
	}
	return ids
}

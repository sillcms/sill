package importer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
)

// DatabaseSnapshot is the normalized WordPress content read from one
// consistent database snapshot. The document is unexported so callers pass the
// snapshot through unchanged into the same scan and import pipeline WXR uses.
type DatabaseSnapshot struct {
	SiteURL  string
	document wxrImportDocument
}

const databaseSnapshotVersion = 1

type storedDatabaseSnapshot struct {
	Version int                    `json:"version"`
	SiteURL string                 `json:"site_url"`
	Authors []map[string]string    `json:"authors"`
	Terms   []storedTermDefinition `json:"terms"`
	Items   []storedItem           `json:"items"`
}

type storedTermDefinition struct {
	Legacy string            `json:"legacy,omitempty"`
	Flat   map[string]string `json:"flat"`
}

type storedTermRef struct {
	Domain   string `json:"domain"`
	Nicename string `json:"nicename"`
	Name     string `json:"name"`
}

type storedItem struct {
	Fields   map[string]string   `json:"fields"`
	Content  string              `json:"content"`
	Excerpt  string              `json:"excerpt"`
	Meta     map[string]string   `json:"meta"`
	Terms    []storedTermRef     `json:"terms"`
	Comments []map[string]string `json:"comments"`
}

var errInvalidDatabaseSnapshot = errors.New("the stored WordPress database snapshot cannot be read")

func encodeDatabaseSnapshot(snapshot DatabaseSnapshot) ([]byte, error) {
	stored := storedDatabaseSnapshot{
		Version: databaseSnapshotVersion,
		SiteURL: snapshot.SiteURL,
		Authors: make([]map[string]string, 0, len(snapshot.document.authors)),
		Terms:   make([]storedTermDefinition, 0, len(snapshot.document.terms)),
		Items:   make([]storedItem, 0, len(snapshot.document.items)),
	}
	for _, author := range snapshot.document.authors {
		stored.Authors = append(stored.Authors, maps.Clone(author))
	}
	for _, def := range snapshot.document.terms {
		stored.Terms = append(stored.Terms, storedTermDefinition{Legacy: def.legacy, Flat: maps.Clone(def.flat)})
	}
	for _, item := range snapshot.document.items {
		out := storedItem{
			Fields:   maps.Clone(item.fields),
			Content:  item.content,
			Excerpt:  item.excerpt,
			Meta:     maps.Clone(item.meta),
			Terms:    make([]storedTermRef, 0, len(item.terms)),
			Comments: make([]map[string]string, 0, len(item.comments)),
		}
		for _, ref := range item.terms {
			out.Terms = append(out.Terms, storedTermRef(ref))
		}
		for _, comment := range item.comments {
			out.Comments = append(out.Comments, maps.Clone(comment))
		}
		stored.Items = append(stored.Items, out)
	}
	return json.Marshal(stored)
}

func decodeDatabaseSnapshot(r io.Reader) (DatabaseSnapshot, error) {
	// Snapshot writes use the same byte budget as a WXR upload. The limit also
	// keeps a corrupted private object from expanding without bound in memory.
	data, err := io.ReadAll(io.LimitReader(r, MaxWXRBytes+1))
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	if len(data) > MaxWXRBytes {
		return DatabaseSnapshot{}, ErrTooLarge
	}
	var stored storedDatabaseSnapshot
	if err := json.Unmarshal(data, &stored); err != nil {
		return DatabaseSnapshot{}, errInvalidDatabaseSnapshot
	}
	if stored.Version != databaseSnapshotVersion || len(stored.Items) > maxWXRItems {
		return DatabaseSnapshot{}, errInvalidDatabaseSnapshot
	}
	snapshot := DatabaseSnapshot{SiteURL: stored.SiteURL}
	for _, author := range stored.Authors {
		snapshot.document.authors = append(snapshot.document.authors, maps.Clone(author))
	}
	for _, def := range stored.Terms {
		snapshot.document.terms = append(snapshot.document.terms, wxrTermDefinition{legacy: def.Legacy, flat: maps.Clone(def.Flat)})
	}
	for _, item := range stored.Items {
		out := wxrItem{
			fields:  maps.Clone(item.Fields),
			content: item.Content,
			excerpt: item.Excerpt,
			meta:    maps.Clone(item.Meta),
		}
		for _, ref := range item.Terms {
			out.terms = append(out.terms, wxrTermRef(ref))
		}
		for _, comment := range item.Comments {
			out.comments = append(out.comments, maps.Clone(comment))
		}
		snapshot.document.items = append(snapshot.document.items, out)
	}
	return snapshot, nil
}

// scanDatabaseDocument applies the same per-object scan normalization as the
// streaming WXR scanner. resumePosition is the count of top-level document
// objects already checkpointed, stored in the run checkpoint's offset field.
func scanDatabaseDocument(ctx context.Context, doc wxrImportDocument, resumePosition int64, state *scanState,
	progress func(objects []ObjectIdentity, position int64) error) error {
	position := int64(0)
	// The position is the count of document objects the scan has passed.
	// Objects at or before the resume position committed with the checkpoint
	// already: applying their counts again would double them.
	step := func(process func() []ObjectIdentity) error {
		position++
		if position <= resumePosition {
			return nil
		}
		objects := process()
		state.Elements++
		if progress != nil {
			return progress(objects, position)
		}
		return nil
	}
	for _, author := range doc.authors {
		if err := ctx.Err(); err != nil {
			return err
		}
		flat := author
		if err := step(func() []ObjectIdentity { return state.processAuthor(flat) }); err != nil {
			return err
		}
	}
	for _, def := range doc.terms {
		if err := ctx.Err(); err != nil {
			return err
		}
		term := def
		if err := step(func() []ObjectIdentity { return state.processTermDefinition(term) }); err != nil {
			return err
		}
	}
	for i := range doc.items {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := doc.items[i]
		if err := step(func() []ObjectIdentity { return state.processItem(item) }); err != nil {
			return err
		}
	}
	return nil
}

func permalinkMappingsFromDocument(ctx context.Context, doc wxrImportDocument, sourceRef string) ([]PermalinkMapping, error) {
	data := newPermalinkScanData()
	for _, flat := range doc.authors {
		data.addAuthor(flat["author_id"], flat["author_login"])
	}
	for _, def := range doc.terms {
		data.addTermDefinition(def)
	}
	for i := range doc.items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data.addItem(doc.items[i])
	}
	return data.mappings(ctx, sourceRef)
}

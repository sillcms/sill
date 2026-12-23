package content

import "encoding/json"

// WithDraft returns e with the editor's unsaved fields from in, checked as a
// save would check them. Type, slug and language stay the stored ones: the
// preview draws the entry where it lives, not where an unsaved edit would move
// it.
func WithDraft(e Entry, in Input) (Entry, error) {
	in.Type, in.Slug, in.Lang = e.Type, e.Slug, e.Lang
	in.kept = []json.RawMessage{e.Body}
	if err := in.validate(); err != nil {
		return Entry{}, err
	}
	e.Title = in.Title
	e.Body = in.Body
	e.SEO = in.SEO
	if in.Excerpt != nil {
		e.Excerpt = *in.Excerpt
	}
	if in.CoverMediaID.Set {
		e.CoverMediaID = in.CoverMediaID.ID
	}
	return e, nil
}

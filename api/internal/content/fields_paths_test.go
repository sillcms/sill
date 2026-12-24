package content_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/releases"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func (f fieldsFixture) requireApproval(t *testing.T, on bool) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_settings (id, require_approval) VALUES (true, $1)
		ON CONFLICT (id) DO UPDATE SET require_approval = $1`, on); err != nil {
		t.Fatal(err)
	}
}

// TestFieldsSurviveEveryWritePath sends a live entry with a value in each kind
// of field through every write that copies an entry's content between entries,
// working drafts, revisions and release pins. A copy that leaves the fields
// column out gives the entry an empty set.
func TestFieldsSurviveEveryWritePath(t *testing.T) {
	type path struct {
		*testing.T
		fieldsFixture
		admin *auth.User
		terms *terms.Store
		pins  *releases.Store
		entry content.Entry
		input content.Input
	}
	must := func(p path, e content.Entry, err error) content.Entry {
		p.Helper()
		if err != nil {
			p.Fatal(err)
		}
		return e
	}
	setStatus := func(p path, id uuid.UUID, status string, at *time.Time) content.Entry {
		p.Helper()
		e, err := p.SetStatusAs(p.Context(), id, status, at, p.admin)
		return must(p, e, err)
	}
	newTag := func(p path) uuid.UUID {
		p.Helper()
		tag, err := p.terms.Create(p.Context(), terms.Input{Taxonomy: "tag", Slug: "news", Lang: "en", Name: "News"})
		if err != nil {
			p.Fatal(err)
		}
		return tag.ID
	}
	// draft saves a new title only, so the fields have to come from the entry. A
	// live entry gets a working draft.
	draft := func(p path) content.Entry {
		p.Helper()
		in := p.input
		in.Title, in.Fields = "Retitled", nil
		return p.save(p.T, p.entry.ID, in)
	}
	// setTerms puts one tag on the entry while the site requires approval, which
	// creates the working draft.
	setTerms := func(p path) content.Entry {
		p.Helper()
		p.requireApproval(p.T, true)
		if err := p.terms.SetEntryTermsBy(p.Context(), p.entry.ID, []uuid.UUID{newTag(p)}, "", p.editor); err != nil {
			p.Fatal(err)
		}
		e, err := p.GetForEdit(p.Context(), p.entry.ID)
		if must(p, e, err); !e.HasDraft {
			p.Fatal("the term change made no working draft")
		}
		return e
	}
	publishDraft := func(p path, e content.Entry) uuid.UUID {
		p.Helper()
		e, err := p.PublishDraftOverridingApproval(p.Context(), e.ID, e.Version, p.admin)
		return must(p, e, err).ID
	}
	release := func(p path, change func(id uuid.UUID)) {
		p.Helper()
		r, err := p.pins.Create(p.Context(), "Release", p.editor)
		if err != nil {
			p.Fatal(err)
		}
		if _, _, err := p.pins.AddEntry(p.Context(), r.ID, p.entry.ID, p.editor); err != nil {
			p.Fatal(err)
		}
		change(r.ID)
		if _, err := p.pins.Publish(p.Context(), r.ID, nil, p.editor); err != nil {
			p.Fatal(err)
		}
	}

	for name, send := range map[string]func(p path) uuid.UUID{
		"term change": func(p path) uuid.UUID { return publishDraft(p, setTerms(p)) },
		"bulk tag": func(p path) uuid.UUID {
			p.requireApproval(p.T, true)
			tag := newTag(p)
			results, err := p.Bulk(p.Context(), content.BulkInput{Action: content.BulkAddTag, IDs: []uuid.UUID{p.entry.ID}, TermID: &tag}, p.editor)
			if err != nil || len(results) != 1 || !results[0].OK {
				p.Fatalf("bulk tag = %+v, %v", results, err)
			}
			e, err := p.GetForEdit(p.Context(), p.entry.ID)
			return publishDraft(p, must(p, e, err))
		},
		"term change, then unpublish": func(p path) uuid.UUID {
			setTerms(p)
			return setStatus(p, p.entry.ID, "draft", nil).ID
		},
		"status changes": func(p path) uuid.UUID {
			for _, status := range []string{"private", "trash", "draft", "published"} {
				setStatus(p, p.entry.ID, status, nil)
			}
			return p.entry.ID
		},
		"unpublish, then save": func(p path) uuid.UUID {
			setStatus(p, p.entry.ID, "draft", nil)
			return draft(p).ID
		},
		"draft, then unpublish": func(p path) uuid.UUID {
			draft(p)
			return setStatus(p, p.entry.ID, "draft", nil).ID
		},
		"draft, then schedule the entry": func(p path) uuid.UUID {
			draft(p)
			at := time.Now().Add(time.Hour)
			return setStatus(p, p.entry.ID, "scheduled", &at).ID
		},
		"scheduled draft": func(p path) uuid.UUID {
			draft(p)
			if _, err := p.ScheduleDraft(p.Context(), p.entry.ID, time.Now().Add(time.Hour), p.editor); err != nil {
				p.Fatal(err)
			}
			if _, err := p.pool.Exec(p.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute'`); err != nil {
				p.Fatal(err)
			}
			if err := p.ApplyDueDraft(p.Context(), p.entry.ID); err != nil {
				p.Fatal(err)
			}
			return p.entry.ID
		},
		"duplicate of a draft": func(p path) uuid.UUID {
			draft(p)
			e, err := p.Duplicate(p.Context(), p.entry.ID, p.editor)
			return must(p, e, err).ID
		},
		"export and import": func(p path) uuid.UUID {
			var out bytes.Buffer
			keep := func(e content.Entry) bool { return e.ID == p.entry.ID }
			if _, err := p.ExportJSONL(p.Context(), "", &out, keep, func(int) error { return nil }); err != nil {
				p.Fatal(err)
			}
			var e content.Entry
			if err := json.Unmarshal(out.Bytes(), &e); err != nil {
				p.Fatal(err)
			}
			in := p.input
			in.Slug, in.Fields = "imported", e.Fields
			if _, err := p.ImportEntries(p.Context(), []content.ImportEntry{{Input: in}}); err != nil {
				p.Fatal(err)
			}
			var id uuid.UUID
			if err := p.pool.QueryRow(p.Context(), `SELECT id FROM entries WHERE slug = 'imported'`).Scan(&id); err != nil {
				p.Fatal(err)
			}
			return id
		},
		"restore": func(p path) uuid.UUID {
			in := p.input
			in.Fields = json.RawMessage(`{"venue":"Barn","starts_on":null,"level":null,"cost_center":null,"poster":null,"speakers":null}`)
			publishDraft(p, p.save(p.T, p.entry.ID, in))
			revisions, err := p.ListRevisions(p.Context(), p.entry.ID)
			if err != nil {
				p.Fatal(err)
			}
			e, err := p.RestoreRevision(p.Context(), p.entry.ID, revisions[len(revisions)-1].ID, p.editor)
			return publishDraft(p, must(p, e, err))
		},
		"release of a draft": func(p path) uuid.UUID {
			draft(p)
			release(p, func(uuid.UUID) {})
			return p.entry.ID
		},
		"release of a new entry": func(p path) uuid.UUID {
			setStatus(p, p.entry.ID, "draft", nil)
			release(p, func(uuid.UUID) {})
			return p.entry.ID
		},
		"release re-pinned to the latest": func(p path) uuid.UUID {
			draft(p)
			release(p, func(id uuid.UUID) {
				draft(p)
				if _, err := p.pins.Use(p.Context(), id, p.entry.ID, "latest", p.editor); err != nil {
					p.Fatal(err)
				}
			})
			return p.entry.ID
		},
		// The pin goes live and the newer draft stays, so both have to keep the fields.
		"release that keeps its pin beside a newer draft": func(p path) uuid.UUID {
			draft(p)
			release(p, func(id uuid.UUID) {
				in := p.input
				in.Title, in.Fields = "Newer", nil
				p.save(p.T, p.entry.ID, in)
				if _, err := p.pins.Use(p.Context(), id, p.entry.ID, "pinned", p.editor); err != nil {
					p.Fatal(err)
				}
			})
			live, err := p.Get(p.Context(), p.entry.ID)
			wantFields(p.T, "live fields beside the newer draft", must(p, live, err).Fields, string(p.input.Fields))
			return p.entry.ID
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFieldsFixture(t)
			person := f.create(t, content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"})
			in := event("kept", "en", `{"venue":"Hall","starts_on":"2027-01-31","level":"high","cost_center":"C-7","poster":"`+
				f.media(t, "image/png").String()+`","speakers":["`+person.ID.String()+`"]}`)
			got, err := f.GetForEdit(t.Context(), send(path{
				T: t, fieldsFixture: f, input: in, entry: f.publish(t, f.create(t, in)),
				admin: &auth.User{ID: testdb.User(t, f.pool, "administrator"), Role: auth.RoleAdministrator},
				terms: terms.NewStore(f.pool, f.notify), pins: releases.NewStore(f.pool, f.Store),
			}))
			if err != nil {
				t.Fatal(err)
			}
			wantFields(t, "fields at the end", got.Fields, string(in.Fields))
		})
	}
}

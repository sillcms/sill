package releases_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/releases"
)

// entryEvents records the webhook events of each entry.
type entryEvents map[uuid.UUID][]content.Entry

func (r entryEvents) EntryEventTx(_ context.Context, _ pgx.Tx, _ string, e content.Entry) error {
	r[e.ID] = append(r[e.ID], e)
	return nil
}

func (f releaseFixture) declare(t *testing.T, types ...model.Type) {
	t.Helper()
	for i := range types {
		key := types[i].Key
		types[i].Label, types[i].Singular, types[i].Plural = key, key, key+"s"
		types[i].Icon, types[i].ListColumns = "box", []string{"title"}
	}
	m, err := model.New(types...)
	if err != nil {
		t.Fatal(err)
	}
	f.content.WithModel(m)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de'), ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
}

func (f releaseFixture) live(t *testing.T, in content.Input) content.Entry {
	t.Helper()
	e, err := f.content.Create(t.Context(), in, f.editor)
	if err == nil {
		e, err = f.content.SetStatus(t.Context(), e.ID, "published")
	}
	if err != nil {
		t.Fatalf("publish %s/%s: %v", in.Lang, in.Slug, err)
	}
	return e
}

func (f releaseFixture) save(t *testing.T, id uuid.UUID, in content.Input) {
	t.Helper()
	if _, err := f.content.Save(t.Context(), id, in, f.editor, content.SaveOptions{}); err != nil {
		t.Fatalf("save %s/%s: %v", in.Lang, in.Slug, err)
	}
}

// saveLive saves a published entry and publishes its working draft.
func (f releaseFixture) saveLive(t *testing.T, id uuid.UUID, in content.Input) {
	t.Helper()
	f.save(t, id, in)
	draft, err := f.content.GetForEdit(t.Context(), id)
	if err == nil {
		_, err = f.content.PublishDraft(t.Context(), id, draft.Version, f.editor)
	}
	if err != nil {
		t.Fatalf("publish the draft of %s/%s: %v", in.Lang, in.Slug, err)
	}
}

// wantOwnRoom checks that a working draft has the room its editor chose, and
// that publishing it asks what to do about the other one of its translation.
func (f releaseFixture) wantOwnRoom(t *testing.T, id uuid.UUID, room string) {
	t.Helper()
	draft, err := f.content.GetForEdit(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if string(draft.Fields) != `{"room":"`+room+`"}` {
		t.Errorf("draft = %s, want room %s, which its editor chose", draft.Fields, room)
	}
	_, err = f.content.PublishDraft(t.Context(), id, draft.Version, f.editor)
	var refused content.ValidationError
	if !errors.As(err, &refused) || refused.Field != "fields.room" || !strings.Contains(refused.Msg, "now follows another one") {
		t.Errorf("publish the draft = %v, want the editor asked about the room", err)
	}
}

func (f releaseFixture) releaseOf(t *testing.T, ids ...uuid.UUID) releases.Release {
	t.Helper()
	r, err := f.store.Create(t.Context(), "Release", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, _, err := f.store.AddEntry(t.Context(), r.ID, id, f.editor); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// Both languages move a shared link from Ada to Grace in the release that turns
// Ada into a post. The value Ada has on the site when the release starts does
// not matter.
func TestReleaseChecksSharedLinksAsItLeavesThem(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "person"},
		model.Type{Key: "event", Fields: []model.Field{model.References("speakers", "person").NotTranslatable()}})
	person := content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"}
	ada := f.live(t, person)
	grace := f.live(t, content.Input{Type: "person", Slug: "grace", Lang: "en", Title: "Grace"})
	speakers := func(e content.Entry) json.RawMessage {
		return json.RawMessage(`{"speakers":["` + e.ID.String() + `"]}`)
	}

	// Without an English entry the German one is the source, so its draft can
	// take a value of its own.
	german := content.Input{Type: "event", Slug: "treffen", Lang: "de", Title: "Treffen", Fields: speakers(ada)}
	de := f.live(t, german)
	german.Fields = speakers(grace)
	f.save(t, de.ID, german)
	english := content.Input{Type: "event", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: speakers(ada), TranslationGroup: &de.TranslationGroup}
	en := f.live(t, english)
	english.Fields = speakers(grace)
	f.save(t, en.ID, english)
	person.Type = "post"
	f.save(t, ada.ID, person)

	r := f.releaseOf(t, de.ID, en.ID, ada.ID)
	if _, err := f.store.Publish(t.Context(), r.ID, nil, f.editor); err != nil {
		t.Fatalf("publish: %v", err)
	}
	for _, id := range []uuid.UUID{de.ID, en.ID} {
		got, err := f.content.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got.Fields), grace.ID.String()) {
			t.Errorf("%s fields = %s, want Grace as speaker", got.Lang, got.Fields)
		}
	}
}

// Two pins that are refused because of each other are not both left out, and
// neither is a pin that only another refused one stands in the way of.
func TestSkipFailedLeavesOutOnlyWhatStaysRefused(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "person", Fields: []model.Field{model.Text("role")}},
		model.Type{Key: "event", Fields: []model.Field{model.Reference("speaker", "person")}},
		model.Type{Key: "talk", Fields: []model.Field{model.Text("role").Required()}})
	// The person becomes a talk without the role that one needs, so it stays a
	// person, and the event that links to it can go.
	person := content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada", Fields: json.RawMessage(`{"role":"Host"}`)}
	ada := f.live(t, person)
	event := content.Input{Type: "event", Slug: "meetup", Lang: "en", Title: "Meetup", Fields: json.RawMessage(`{"speaker":"` + ada.ID.String() + `"}`)}
	meetup, err := f.content.Create(t.Context(), event, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	person.Type = "talk"
	f.save(t, ada.ID, person)
	r := f.releaseOf(t, meetup.ID, ada.ID)
	if _, err := f.pool.Exec(t.Context(), `UPDATE release_entries SET fields = '{}' WHERE entry_id = $1`, ada.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE releases SET status = 'failed' WHERE id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	_, skipped, err := f.store.PublishAvailable(t.Context(), r.ID, nil, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 1 || skipped[0].EntryID != ada.ID || !strings.Contains(skipped[0].Reason, "Role is required") {
		t.Errorf("skipped = %+v, want only the talk without a role", skipped)
	}
	f.requireEntryStatus(t, meetup.ID, "published")
}

// Two translations agree on a new room, and both link to a person whose own pin
// is wrong. Only that person is left out, whichever pin is looked at first.
func TestSkipFailedKeepsTranslationsThatAgree(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "person"},
		model.Type{Key: "event", Fields: []model.Field{model.Text("room").NotTranslatable(), model.Reference("speaker", "person")}},
		model.Type{Key: "talk", Fields: []model.Field{model.Text("role").Required()}})
	person := content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"}
	ada := f.live(t, person)
	german := content.Input{Type: "event", Slug: "treffen", Lang: "de", Title: "Treffen", Fields: json.RawMessage(`{"room":"A"}`)}
	de := f.live(t, german)
	english := content.Input{Type: "event", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"room":"A"}`), TranslationGroup: &de.TranslationGroup}
	en := f.live(t, english)
	german.Title, english.Title = "Neues Treffen", "New meeting"
	f.save(t, de.ID, german)
	f.save(t, en.ID, english)
	f.save(t, ada.ID, withFields(content.Input{Type: "talk", Slug: "ada", Lang: "en", Title: "Ada"}, `{"role":"Host"}`))
	r := f.releaseOf(t, de.ID, en.ID, ada.ID)
	if _, err := f.pool.Exec(t.Context(), `UPDATE release_entries SET fields = CASE WHEN entry_id = $1 THEN '{}'
		ELSE jsonb_build_object('room', 'B', 'speaker', $1::text) END`, ada.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE releases SET status = 'failed' WHERE id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	_, skipped, err := f.store.PublishAvailable(t.Context(), r.ID, nil, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 1 || skipped[0].EntryID != ada.ID {
		t.Errorf("skipped = %+v, want only the talk without a role", skipped)
	}
	for _, id := range []uuid.UUID{de.ID, en.ID} {
		if got, err := f.content.Get(t.Context(), id); err != nil || !strings.Contains(string(got.Fields), `"B"`) || !strings.HasPrefix(got.Title, "Ne") {
			t.Errorf("%s is %q with %s (%v), want its pin live", got.Lang, got.Title, got.Fields, err)
		}
	}
}

// Two events swap their unique codes, so they can only go together. Two pins
// that are wrong for both, in themselves or for what they link to, do not hold
// them back.
func TestSkipFailedKeepsEntriesThatSwapAUniqueValue(t *testing.T) {
	for name, wrong := range map[string][2]string{
		"a missing value and a wrong link": {`{}`, `{"role":"Host","partner":"FIRST"}`},
		"two wrong links":                  {`{"role":"Host","partner":"FIRST"}`, `{"role":"Host","partner":"FIRST"}`},
		"a link to one that is wrong":      {`{"role":"Host","guest":"BEN"}`, `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReleaseFixture(t)
			f.declare(t, model.Type{Key: "post"}, model.Type{Key: "person"},
				model.Type{Key: "event", Fields: []model.Field{model.Text("code").Unique(), model.References("speakers", "person")}},
				model.Type{Key: "talk", Fields: []model.Field{model.Text("role").Required(), model.Reference("partner", "person"), model.Reference("guest", "talk")}})
			pinned := func(in content.Input) content.Entry {
				e := f.live(t, in)
				in.Title += " again"
				f.save(t, e.ID, in)
				return e
			}
			first := pinned(content.Input{Type: "event", Slug: "first", Lang: "en", Title: "First", Fields: json.RawMessage(`{"code":"X"}`)})
			second := pinned(content.Input{Type: "event", Slug: "second", Lang: "en", Title: "Second", Fields: json.RawMessage(`{"code":"Y"}`)})
			ada := pinned(content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"})
			ben := pinned(content.Input{Type: "person", Slug: "ben", Lang: "en", Title: "Ben"})
			r := f.releaseOf(t, first.ID, second.ID, ada.ID, ben.ID)
			ids := strings.NewReplacer("FIRST", first.ID.String(), "ADA", ada.ID.String(), "BEN", ben.ID.String())
			for _, table := range []string{"release_entries", "entry_drafts"} {
				for _, pin := range []struct {
					id          uuid.UUID
					typ, fields string
				}{
					{first.ID, "event", `{"code":"Y","speakers":["BEN","ADA"]}`}, {second.ID, "event", `{"code":"X","speakers":["BEN","ADA"]}`},
					{ada.ID, "talk", wrong[0]}, {ben.ID, "talk", wrong[1]},
				} {
					if _, err := f.pool.Exec(t.Context(), `UPDATE `+table+` SET type = $2, fields = $3 WHERE entry_id = $1`, pin.id, pin.typ, ids.Replace(pin.fields)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := f.pool.Exec(t.Context(), `UPDATE releases SET status = 'failed' WHERE id = $1`, r.ID); err != nil {
				t.Fatal(err)
			}
			_, skipped, err := f.store.PublishAvailable(t.Context(), r.ID, nil, f.editor)
			if err != nil {
				t.Fatal(err)
			}
			if len(skipped) != 2 || slices.ContainsFunc(skipped, func(s releases.Skipped) bool { return s.EntryID != ada.ID && s.EntryID != ben.ID }) {
				t.Errorf("skipped = %+v, want the two who became talks", skipped)
			}
			for id, want := range map[uuid.UUID]string{first.ID: `"Y"`, second.ID: `"X"`} {
				if got, err := f.content.Get(t.Context(), id); err != nil || !strings.Contains(string(got.Fields), want) {
					t.Errorf("%s has %s (%v), want code %s", got.Slug, got.Fields, err, want)
				}
			}
		})
	}
}

// Nobody who publishes a release sees what an entry of it replaces in the trash,
// so an admin-only value there stops it, for an editor who may read entries too.
func TestReleaseKeepsAdminOnlyValuesInTheTrash(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "event", Fields: []model.Field{model.Text("budget").NotTranslatable().AdminOnly()}})
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	e := f.live(t, content.Input{Type: "post", Slug: "english", Lang: "en", Title: "English"})
	f.save(t, e.ID, content.Input{Type: "event", Slug: "english", Lang: "en", Title: "English"})
	r := f.releaseOf(t, e.ID)
	trashed, err := f.content.Create(t.Context(), content.Input{Type: "event", Slug: "deutsch", Lang: "de", Title: "Deutsch",
		TranslationGroup: &e.TranslationGroup, Fields: json.RawMessage(`{"budget":"secret"}`)}, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.content.SetStatusAs(t.Context(), trashed.ID, "trash", nil, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Publish(t.Context(), r.ID, nil, f.editor); err == nil || !strings.Contains(err.Error(), "is in the trash") {
		t.Errorf("publish = %v, want it refused for the entry in the trash", err)
	}
	if got, err := f.content.Get(t.Context(), trashed.ID); err != nil || !strings.Contains(string(got.Fields), "secret") {
		t.Errorf("fields in the trash = %s, %v, want them kept", got.Fields, err)
	}
}

// A release holds its own copy of each entry, so pruning has to reach it too.
func TestPrunedFieldDoesNotComeBackWithARelease(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "event", Fields: []model.Field{model.Text("venue"), model.Text("memo")}})
	in := content.Input{Type: "event", Slug: "one", Lang: "en", Title: "One", Fields: json.RawMessage(`{"venue":"Hall","memo":"x"}`)}
	e := f.live(t, in)
	in.Title = "One again"
	f.save(t, e.ID, in)
	r := f.releaseOf(t, e.ID)

	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "event", Fields: []model.Field{model.Text("venue")}})
	if _, err := f.content.PruneOrphanedFields(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Publish(t.Context(), r.ID, nil, f.editor); err != nil {
		t.Fatal(err)
	}
	var fields, title string
	if err := f.pool.QueryRow(t.Context(), `SELECT fields, title FROM entries WHERE id = $1`, e.ID).Scan(&fields, &title); err != nil {
		t.Fatal(err)
	}
	if title != "One again" || strings.Contains(fields, "memo") {
		t.Errorf("published %q with %s, want the pinned title without the pruned field", title, fields)
	}
}

// A publish that already read the release would write the pruned value back.
func TestPruneWaitsForAReleaseThatIsBeingPublished(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "event", Fields: []model.Field{model.Text("memo")}})
	in := content.Input{Type: "event", Slug: "one", Lang: "en", Title: "One"}
	e := f.live(t, in)
	in.Fields = json.RawMessage(`{"memo":"x"}`)
	f.save(t, e.ID, in)
	r := f.releaseOf(t, e.ID)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "event"})

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	publishing, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = publishing.Rollback(t.Context()) }()
	if _, err := publishing.Exec(ctx, `SELECT 1 FROM releases WHERE id = $1 FOR NO KEY UPDATE`, r.ID); err != nil {
		t.Fatal(err)
	}
	pruned := make(chan error, 1)
	go func() {
		_, err := f.content.PruneOrphanedFields(ctx)
		pruned <- err
	}()
	for waiting := false; !waiting; time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-pruned:
			t.Fatalf("prune = %v before the publish ended, want it to wait", err)
		default:
		}
		if err := publishing.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := publishing.Exec(ctx, `UPDATE entries SET fields = '{"memo":"x"}' WHERE id = $1`, e.ID); err != nil {
		t.Fatal(err)
	}
	if err := publishing.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-pruned; err != nil {
		t.Fatal(err)
	}
	if left, err := f.content.OrphanedFields(ctx); err != nil || len(left) != 0 {
		t.Errorf("orphans after both ended = %+v, %v, want none", left, err)
	}
}

// The reason stays with an entry whose reader may not be allowed to see the
// others, so it does not name them. Each of the three links to the next as a
// person, so one that is fine by itself can still not go with another.
func TestReasonDoesNotNameAnotherEntry(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "person"},
		model.Type{Key: "talk", Fields: []model.Field{model.Reference("partner", "person")}})
	names := []string{"Ada", "Ben", "Cleo"}
	var ids []uuid.UUID
	for _, name := range names {
		ids = append(ids, f.live(t, content.Input{Type: "person", Slug: strings.ToLower(name), Lang: "en", Title: name}).ID)
	}
	for i, name := range names {
		f.save(t, ids[i], content.Input{Type: "talk", Slug: strings.ToLower(name), Lang: "en", Title: name,
			Fields: json.RawMessage(`{"partner":"` + ids[(i+1)%3].String() + `"}`)})
	}
	r := f.releaseOf(t, ids...)
	_, err := f.store.Publish(t.Context(), r.ID, nil, f.editor)
	var conflict content.PublishConflictError
	if !errors.As(err, &conflict) || len(conflict.Blockers) != 2 {
		t.Fatalf("publish = %v, want two blockers", err)
	}
	for _, b := range conflict.Blockers {
		if slices.ContainsFunc(names, func(name string) bool { return strings.Contains(b.Reason, name) }) {
			t.Errorf("reason for %q names an entry: %s", b.Title, b.Reason)
		}
	}
}

// Two persons who become talks each link to the other as a person, so only one
// of them can go.
func TestSkipFailedLetsOneOfACircleGo(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "person"},
		model.Type{Key: "talk", Fields: []model.Field{model.Reference("partner", "person")}})
	ada := f.live(t, content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"})
	ben := f.live(t, content.Input{Type: "person", Slug: "ben", Lang: "en", Title: "Ben"})
	f.save(t, ada.ID, content.Input{Type: "talk", Slug: "ada", Lang: "en", Title: "Ada", Fields: json.RawMessage(`{"partner":"` + ben.ID.String() + `"}`)})
	f.save(t, ben.ID, content.Input{Type: "talk", Slug: "ben", Lang: "en", Title: "Ben", Fields: json.RawMessage(`{"partner":"` + ada.ID.String() + `"}`)})
	r := f.releaseOf(t, ada.ID, ben.ID)
	if _, err := f.pool.Exec(t.Context(), `UPDATE releases SET status = 'failed' WHERE id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	_, skipped, err := f.store.PublishAvailable(t.Context(), r.ID, nil, f.editor)
	if err != nil || len(skipped) != 1 {
		t.Errorf("skipped = %+v (%v), want one of the two", skipped, err)
	}
}

type queryCount struct{ atomic.Int64 }

func (q *queryCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.Add(1)
	return ctx
}

func (*queryCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Each three persons become talks that link to the next as a person, so one of
// the three can go. The work to find that out grows with the number of entries,
// not with its square.
func TestReleaseChecksManyCirclesInOneGo(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "person"},
		model.Type{Key: "talk", Fields: []model.Field{model.Reference("partner", "person")}})
	var queries queryCount
	config := f.pool.Config()
	config.ConnConfig.Tracer = &queries
	counted, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(counted.Close)
	store := releases.NewStore(counted, f.content)
	publish := func(circles int) int64 {
		t.Helper()
		var ids []uuid.UUID
		in := func(i int) content.Input {
			return content.Input{Type: "person", Slug: fmt.Sprintf("p-%d-%d", circles, i), Lang: "en", Title: "Person"}
		}
		for i := range 3 * circles {
			ids = append(ids, f.live(t, in(i)).ID)
		}
		for i, id := range ids {
			talk := in(i)
			talk.Type = "talk"
			f.save(t, id, withFields(talk, `{"partner":"`+ids[i/3*3+(i+1)%3].String()+`"}`))
		}
		r := f.releaseOf(t, ids...)
		queries.Store(0)
		_, err := store.Publish(t.Context(), r.ID, nil, f.editor)
		var conflict content.PublishConflictError
		if !errors.As(err, &conflict) || len(conflict.Blockers) != 2*circles {
			t.Fatalf("publish %d circles = %v, want two blockers of each", circles, err)
		}
		return queries.Load()
	}
	if few, many := publish(4), publish(16); many > 5*few {
		t.Errorf("%d queries for 12 entries and %d for 48, want about four times as many", few, many)
	}
}

// The editor went back to the old room after the pin and kept the pin: the pin
// goes live and the draft keeps the old room, although the site had it before.
func TestReleaseLeavesNewerSharedValuesInTheDraft(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "event", Fields: []model.Field{model.Text("room").NotTranslatable()}})
	english := content.Input{Type: "event", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"room":"A"}`)}
	en := f.live(t, english)
	german := content.Input{Type: "event", Slug: "treffen", Lang: "de", Title: "Treffen", TranslationGroup: &en.TranslationGroup}
	de := f.live(t, german)
	f.save(t, en.ID, withFields(english, `{"room":"B"}`))
	german.Title = "Pinned"
	f.save(t, de.ID, german)
	r := f.releaseOf(t, en.ID, de.ID)
	german.Title = "Newer"
	f.save(t, de.ID, withFields(german, `{"room":"A"}`))
	if _, err := f.store.Use(t.Context(), r.ID, de.ID, "pinned", f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE release_entries SET fields = '{"room":"B"}' WHERE entry_id = $1`, de.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Publish(t.Context(), r.ID, nil, f.editor); err != nil {
		t.Fatal(err)
	}
	var live, draft, title string
	if err := f.pool.QueryRow(t.Context(), `SELECT e.fields->>'room', d.fields->>'room', d.title
		FROM entries e JOIN entry_drafts d ON d.entry_id = e.id WHERE e.id = $1`, de.ID).Scan(&live, &draft, &title); err != nil {
		t.Fatal(err)
	}
	if live != "B" || draft != "A" || title != "Newer" {
		t.Errorf("live room %s, draft %q with room %s, want B live and the newer draft with A", live, title, draft)
	}
}

// The German draft is an event before the English talk becomes one in a release.
// It still has the room of the talks, so it gets the one of the event.
func TestReleaseGivesSharedValuesToADraftOfTheirType(t *testing.T) {
	f := newReleaseFixture(t)
	room := []model.Field{model.Text("room").NotTranslatable()}
	f.declare(t, model.Type{Key: "event", Fields: room}, model.Type{Key: "talk", Fields: room})
	english := content.Input{Type: "talk", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"room":"A"}`)}
	en := f.live(t, english)
	german := content.Input{Type: "talk", Slug: "treffen", Lang: "de", Title: "Treffen", TranslationGroup: &en.TranslationGroup}
	de := f.live(t, german)
	english.Type, german.Type = "event", "event"
	f.save(t, de.ID, german)
	f.save(t, en.ID, withFields(english, `{"room":"B"}`))
	if _, err := f.store.Publish(t.Context(), f.releaseOf(t, en.ID).ID, nil, f.editor); err != nil {
		t.Fatal(err)
	}
	draft, err := f.content.GetForEdit(t.Context(), de.ID)
	if err != nil {
		t.Fatal(err)
	}
	live, err := f.content.PublishDraft(t.Context(), de.ID, draft.Version, f.editor)
	if err != nil {
		t.Fatalf("publish the draft: %v", err)
	}
	if string(draft.Fields) != `{"room":"B"}` || string(live.Fields) != `{"room":"B"}` {
		t.Errorf("draft %s, live %s, want room B in both", draft.Fields, live.Fields)
	}
}

// The German draft is an event before there is another one, and its editor chose
// the room. That the English talk has the same room does not make it a value the
// draft got from there, so it stays when the talk becomes an event.
func TestADraftKeepsAValueThatOnlyAnotherTypeHad(t *testing.T) {
	setup := func(t *testing.T) (f releaseFixture, en, de content.Entry, english content.Input) {
		f = newReleaseFixture(t)
		room := []model.Field{model.Text("room").NotTranslatable()}
		f.declare(t, model.Type{Key: "post"}, model.Type{Key: "event", Fields: room}, model.Type{Key: "talk", Fields: room})
		english = content.Input{Type: "talk", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"room":"A"}`)}
		en = f.live(t, english)
		german := content.Input{Type: "post", Slug: "treffen", Lang: "de", Title: "Treffen", TranslationGroup: &en.TranslationGroup}
		de = f.live(t, german)
		german.Type, english.Type = "event", "event"
		f.save(t, de.ID, withFields(german, `{"room":"A"}`))
		return f, en, de, withFields(english, `{"room":"B"}`)
	}
	t.Run("published draft", func(t *testing.T) {
		f, en, de, english := setup(t)
		f.saveLive(t, en.ID, english)
		f.wantOwnRoom(t, de.ID, "A")
	})
	t.Run("release", func(t *testing.T) {
		f, en, de, english := setup(t)
		f.save(t, en.ID, english)
		if _, err := f.store.Publish(t.Context(), f.releaseOf(t, en.ID).ID, nil, f.editor); err != nil {
			t.Fatal(err)
		}
		f.wantOwnRoom(t, de.ID, "A")
	})
}

// The room of a draft and the one of a translation can become the same without
// one having it from the other. The draft then keeps its room when the
// translation changes, and its editor is asked.
func TestADraftKeepsARoomThatATranslationGotLater(t *testing.T) {
	// Both are live talks in room A, and the working draft of the German one is
	// an event in room B.
	setup := func(t *testing.T) (f releaseFixture, en, de uuid.UUID, english, german content.Input) {
		f = newReleaseFixture(t)
		room := []model.Field{model.Text("room").NotTranslatable()}
		f.declare(t, model.Type{Key: "event", Fields: room}, model.Type{Key: "talk", Fields: room})
		english = content.Input{Type: "talk", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"room":"A"}`)}
		source := f.live(t, english)
		german = content.Input{Type: "talk", Slug: "treffen", Lang: "de", Title: "Treffen", TranslationGroup: &source.TranslationGroup}
		de = f.live(t, german).ID
		german.Type = "event"
		f.save(t, de, withFields(german, `{"room":"B"}`))
		return f, source.ID, de, english, german
	}
	asEvent := func(in content.Input, room string) content.Input {
		in.Type = "event"
		return withFields(in, `{"room":"`+room+`"}`)
	}
	t.Run("as another type", func(t *testing.T) {
		f, en, de, english, _ := setup(t)
		f.saveLive(t, en, withFields(english, `{"room":"B"}`))
		f.saveLive(t, en, asEvent(english, "C"))
		f.wantOwnRoom(t, de, "B")
	})
	t.Run("as another type, in a release", func(t *testing.T) {
		f, en, de, english, _ := setup(t)
		f.saveLive(t, en, withFields(english, `{"room":"B"}`))
		f.save(t, en, asEvent(english, "C"))
		if _, err := f.store.Publish(t.Context(), f.releaseOf(t, en).ID, nil, f.editor); err != nil {
			t.Fatal(err)
		}
		f.wantOwnRoom(t, de, "B")
	})
	t.Run("as another type, with a later save of the draft", func(t *testing.T) {
		f, en, de, english, german := setup(t)
		f.saveLive(t, en, withFields(english, `{"room":"B"}`))
		german.Title = "Neuer Titel"
		f.save(t, de, german)
		f.saveLive(t, en, asEvent(english, "C"))
		f.wantOwnRoom(t, de, "B")
	})
	t.Run("as the draft's type", func(t *testing.T) {
		f, en, de, english, _ := setup(t)
		f.saveLive(t, en, asEvent(english, "B"))
		f.saveLive(t, en, asEvent(english, "C"))
		f.wantOwnRoom(t, de, "B")
	})
	t.Run("as the draft's type, with a later change of its terms", func(t *testing.T) {
		f, en, de, english, _ := setup(t)
		f.saveLive(t, en, asEvent(english, "B"))
		if err := pgx.BeginFunc(t.Context(), f.pool, func(tx pgx.Tx) error {
			return content.SaveDraftTermsTx(t.Context(), tx, de, nil, &f.editor.ID)
		}); err != nil {
			t.Fatal(err)
		}
		f.saveLive(t, en, asEvent(english, "C"))
		f.wantOwnRoom(t, de, "B")
	})
	// The English entry is the one that the German talk follows, not the other
	// way round, so its draft has the room from nowhere else.
	t.Run("from the draft's own entry", func(t *testing.T) {
		f, en, de, english, german := setup(t)
		english.Type, english.Fields = "event", nil
		f.save(t, en, english)
		f.saveLive(t, de, asEvent(german, "B"))
		f.wantOwnRoom(t, en, "A")
	})
}

// The draft has its floor from the talks and a room of its own. The floor
// follows when the English talk becomes an event, which must not make the room
// count as the event's because that has the same one.
func TestADraftKeepsItsOwnRoomBesideAFloorThatFollows(t *testing.T) {
	f := newReleaseFixture(t)
	fields := []model.Field{model.Text("room").NotTranslatable(), model.Text("floor").NotTranslatable()}
	f.declare(t, model.Type{Key: "event", Fields: fields}, model.Type{Key: "talk", Fields: fields})
	english := content.Input{Type: "talk", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"room":"A","floor":"1"}`)}
	en := f.live(t, english)
	german := content.Input{Type: "talk", Slug: "treffen", Lang: "de", Title: "Treffen", TranslationGroup: &en.TranslationGroup}
	de := f.live(t, german)
	german.Type, english.Type = "event", "event"
	f.save(t, de.ID, withFields(german, `{"room":"B"}`))
	f.saveLive(t, en.ID, withFields(english, `{"room":"B","floor":"2"}`))
	f.saveLive(t, en.ID, withFields(english, `{"room":"C","floor":"2"}`))
	draft, err := f.content.GetForEdit(t.Context(), de.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Room, Floor string }
	if err := json.Unmarshal(draft.Fields, &got); err != nil {
		t.Fatal(err)
	}
	if got.Room != "B" || got.Floor != "2" {
		t.Errorf("draft = %s, want its own room B and the event's floor 2", draft.Fields)
	}
}

// A save after the translation has the draft's type gives the draft its values,
// so the draft follows, also when the translation changes more than once.
func TestADraftFollowsTheTranslationItWasSavedUnder(t *testing.T) {
	f := newReleaseFixture(t)
	room := []model.Field{model.Text("room").NotTranslatable()}
	f.declare(t, model.Type{Key: "event", Fields: room}, model.Type{Key: "talk", Fields: room})
	english := content.Input{Type: "event", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"room":"A"}`)}
	en := f.live(t, english)
	german := content.Input{Type: "talk", Slug: "treffen", Lang: "de", Title: "Treffen", TranslationGroup: &en.TranslationGroup}
	de := f.live(t, german)
	german.Type = "event"
	f.save(t, de.ID, german)
	for _, room := range []string{"B", "C"} {
		f.saveLive(t, en.ID, withFields(english, `{"room":"`+room+`"}`))
		draft, err := f.content.GetForEdit(t.Context(), de.ID)
		if err != nil {
			t.Fatal(err)
		}
		if string(draft.Fields) != `{"room":"`+room+`"}` {
			t.Errorf("draft = %s, want room %s of the event it follows", draft.Fields, room)
		}
	}
}

// Codes are unique per type, so a draft that turns the translation into a talk
// is not held against the events.
func TestSharedValueIgnoresATranslationsDraftOfAnotherType(t *testing.T) {
	f := newReleaseFixture(t)
	code := []model.Field{model.Text("code").Unique().NotTranslatable()}
	f.declare(t, model.Type{Key: "event", Fields: code}, model.Type{Key: "talk", Fields: code})
	f.live(t, content.Input{Type: "event", Slug: "anderes", Lang: "de", Title: "Anderes", Fields: json.RawMessage(`{"code":"X"}`)})
	english := content.Input{Type: "event", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"code":"A"}`)}
	en, err := f.content.Create(t.Context(), english, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	de := f.live(t, content.Input{Type: "event", Slug: "treffen", Lang: "de", Title: "Treffen", TranslationGroup: &en.TranslationGroup})
	f.save(t, de.ID, content.Input{Type: "talk", Slug: "treffen", Lang: "de", Title: "Treffen", Fields: json.RawMessage(`{"code":"X"}`)})
	f.save(t, en.ID, withFields(english, `{"code":"B"}`))
	got, err := f.content.Get(t.Context(), de.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Fields) != `{"code":"B"}` {
		t.Errorf("translation has %s, want code B", got.Fields)
	}
}

// A translation that is not in the release follows its source, and that must
// not give it a value another entry of its language ends up with.
func TestReleaseChecksTheTranslationsItLeavesOut(t *testing.T) {
	f := newReleaseFixture(t)
	f.declare(t, model.Type{Key: "event", Fields: []model.Field{model.Text("code").Unique().NotTranslatable()}})
	english := content.Input{Type: "event", Slug: "meeting", Lang: "en", Title: "Meeting", Fields: json.RawMessage(`{"code":"A"}`)}
	en := f.live(t, english)
	de := f.live(t, content.Input{Type: "event", Slug: "treffen", Lang: "de", Title: "Treffen", TranslationGroup: &en.TranslationGroup})
	other := content.Input{Type: "event", Slug: "anderes", Lang: "de", Title: "Anderes", Fields: json.RawMessage(`{"code":"X"}`)}
	third := f.live(t, other)
	f.save(t, en.ID, withFields(english, `{"code":"B"}`))
	r := f.releaseOf(t, en.ID)
	// The German one still has A on the site, and the release frees it.
	f.save(t, third.ID, withFields(other, `{"code":"Y"}`))
	if _, _, err := f.store.AddEntry(t.Context(), r.ID, third.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE release_entries SET fields = '{"code":"A"}' WHERE entry_id = $1`, third.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Publish(t.Context(), r.ID, nil, f.editor); err != nil {
		t.Fatalf("publish with a code the release frees: %v", err)
	}
	for id, want := range map[uuid.UUID]string{en.ID: "B", de.ID: "B", third.ID: "A"} {
		got, err := f.content.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if string(got.Fields) != `{"code":"`+want+`"}` {
			t.Errorf("%s/%s fields = %s, want code %s", got.Lang, got.Slug, got.Fields, want)
		}
	}

	// The next release gives the German translation the code the other has.
	if _, err := f.pool.Exec(t.Context(), `DELETE FROM entry_drafts`); err != nil {
		t.Fatal(err)
	}
	f.save(t, en.ID, withFields(english, `{"code":"C"}`))
	r = f.releaseOf(t, en.ID)
	if _, err := f.pool.Exec(t.Context(), `UPDATE release_entries SET fields = '{"code":"A"}' WHERE release_id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	_, err := f.store.Publish(t.Context(), r.ID, nil, f.editor)
	var conflict content.PublishConflictError
	if !errors.As(err, &conflict) || len(conflict.Blockers) != 1 || conflict.Blockers[0].EntryID != en.ID ||
		!strings.Contains(conflict.Blockers[0].Reason, "already used") {
		t.Errorf("publish = %v, want the source refused for the code its translation would get", err)
	}
}

func withFields(in content.Input, fields string) content.Input {
	in.Fields = json.RawMessage(fields)
	return in
}

// randomSite makes random writes to a few translation groups. After each it
// checks that the entries of one type in a group have the same shared fields,
// that a unique value is used once in a type and language, working drafts
// included, and that a link an entry or a working draft just got goes to a
// person. Shared fields of working drafts are not checked: a draft may have a
// value of its own.
type randomSite struct {
	releaseFixture
	*rand.Rand
	events entryEvents
	ids    []uuid.UUID
	// people are what the speakers field may link to, while they are persons.
	people []uuid.UUID
	// rows is every entry as the last check saw it, done how often each kind of
	// write went through.
	rows map[uuid.UUID]siteRow
	done map[string]int
}

type siteRow struct {
	ID, Group                uuid.UUID
	Type, Lang, Slug, Status string
	Fields                   json.RawMessage
	DraftType, DraftLang     string
	DraftFields              json.RawMessage
}

func TestRandomWritesKeepSharedFieldsUniqueValuesAndLinks(t *testing.T) {
	f := newReleaseFixture(t)
	fields := []model.Field{
		model.Text("room").NotTranslatable(), model.Text("code").Unique().NotTranslatable(),
		model.References("speakers", "person").NotTranslatable(), model.Text("venue"),
	}
	f.declare(t, model.Type{Key: "post"}, model.Type{Key: "person"}, model.Type{Key: "event", Fields: fields}, model.Type{Key: "talk", Fields: fields})
	site := randomSite{releaseFixture: f, Rand: rand.New(rand.NewPCG(770, 845)), events: entryEvents{}, rows: map[uuid.UUID]siteRow{}, done: map[string]int{}}
	f.content.WithEntryEvents(site.events)
	for i := range 3 {
		site.people = append(site.people, f.live(t, content.Input{Type: "person", Slug: fmt.Sprintf("person-%d", i), Lang: "en", Title: "Person"}).ID)
	}
	for i := range 4 {
		var group *uuid.UUID
		langs := []string{"en", "de", "fr"}
		site.Shuffle(len(langs), func(i, j int) { langs[i], langs[j] = langs[j], langs[i] })
		for _, lang := range langs[:2+i%2] {
			e := f.live(t, content.Input{Type: "event", Slug: fmt.Sprintf("group-%d", i), Lang: lang, Title: "Event", TranslationGroup: group})
			group, site.ids = &e.TranslationGroup, append(site.ids, e.ID)
		}
	}
	steps := []struct {
		name string
		run  func(t *testing.T) error
	}{
		{"save", site.saveOne}, {"save", site.saveOne}, {"publish draft", site.publishDraft},
		{"status", site.setStatus}, {"restore", site.restore}, {"new translation", site.replaceTranslation},
		{"link target changes type", site.changePerson}, {"release", site.release}, {"release", site.release}, {"release", site.release},
	}
	site.check(t, "start")
	for i := range 120 {
		step := steps[site.IntN(len(steps))]
		clear(site.events)
		err := step.run(t)
		var invalid content.ValidationError
		switch {
		case err == nil:
			site.done[step.name]++
		case !errors.As(err, &invalid) && !errors.Is(err, db.ErrConflict) && !errors.Is(err, db.ErrNotFound):
			t.Fatalf("step %d, %s: %v", i, step.name, err)
		}
		site.check(t, fmt.Sprintf("step %d, %s (%v)", i, step.name, err))
		if t.Failed() {
			return
		}
	}
	for _, name := range []string{"save", "publish draft", "status", "restore", "new translation", "link target changes type", "whole release", "skip failed"} {
		if site.done[name] == 0 {
			t.Errorf("%q never went through, so the test does not cover it (%v)", name, site.done)
		}
	}
}

func (s *randomSite) pick(ids []uuid.UUID) uuid.UUID { return ids[s.IntN(len(ids))] }

// input is a save of e with some of its fields changed, and sometimes its type
// or language.
func (s *randomSite) input(e siteRow) content.Input {
	in := content.Input{Type: e.Type, Slug: e.Slug, Lang: e.Lang, Title: fmt.Sprintf("Title %d", s.IntN(1000))}
	if e.DraftFields != nil {
		in.Type, in.Lang = e.DraftType, e.DraftLang
	}
	if s.IntN(4) == 0 {
		in.Type = []string{"event", "talk", "post"}[s.IntN(3)]
	}
	if s.IntN(8) == 0 {
		in.Lang = []string{"en", "de", "fr"}[s.IntN(3)]
	}
	fields := map[string]any{}
	if in.Type != "post" {
		fields["venue"] = fmt.Sprintf("Venue %d", s.IntN(1000))
		if s.IntN(2) == 0 {
			fields["room"] = []any{"A", "B", "C", nil}[s.IntN(4)]
		}
		if s.IntN(3) == 0 {
			fields["code"] = []any{"1", "2", "3", "4", "5", nil}[s.IntN(6)]
		}
		if s.IntN(3) == 0 {
			fields["speakers"] = []uuid.UUID{s.pick(s.people)}
		}
	}
	in.Fields, _ = json.Marshal(fields)
	return in
}

func (s *randomSite) saveOne(t *testing.T) error {
	id := s.pick(s.ids)
	_, err := s.content.Save(t.Context(), id, s.input(s.rows[id]), s.editor, content.SaveOptions{})
	return err
}

func (s *randomSite) publishDraft(t *testing.T) error {
	drafts := slices.DeleteFunc(slices.Clone(s.ids), func(id uuid.UUID) bool { return s.rows[id].DraftFields == nil })
	if len(drafts) == 0 {
		return db.ErrNotFound
	}
	e, err := s.content.GetForEdit(t.Context(), s.pick(drafts))
	if err != nil {
		return err
	}
	_, err = s.content.PublishDraft(t.Context(), e.ID, e.Version, s.editor)
	return err
}

func (s *randomSite) setStatus(t *testing.T) error {
	_, err := s.content.SetStatusAs(t.Context(), s.pick(s.ids), []string{"draft", "published", "published", "private", "trash", "trash"}[s.IntN(6)], nil, s.editor)
	return err
}

func (s *randomSite) restore(t *testing.T) error {
	for _, id := range s.ids {
		if s.rows[id].Status == "trash" {
			_, err := s.content.SetStatusAs(t.Context(), id, []string{"draft", "published"}[s.IntN(2)], nil, s.editor)
			return err
		}
	}
	return db.ErrNotFound
}

// replaceTranslation deletes an entry and writes a new one in its group, which
// can by then have only entries in the trash.
func (s *randomSite) replaceTranslation(t *testing.T) error {
	i := s.IntN(len(s.ids))
	old := s.rows[s.ids[i]]
	in := s.input(old)
	in.TranslationGroup = &old.Group
	others := s.group(old.Group)
	if len(others) < 2 {
		return db.ErrNotFound
	}
	if s.IntN(2) == 0 {
		for _, id := range others {
			if _, err := s.content.SetStatusAs(t.Context(), id, "trash", nil, s.editor); err != nil {
				return err
			}
		}
		clear(s.events)
	}
	if err := s.content.Delete(t.Context(), old.ID, s.editor); err != nil {
		return err
	}
	e, err := s.content.Create(t.Context(), in, s.editor)
	if err != nil {
		in.Type, in.Lang, in.Fields = old.Type, old.Lang, nil
		e, err = s.content.Create(t.Context(), in, s.editor)
	}
	if err != nil {
		s.ids = slices.Delete(s.ids, i, i+1)
		return err
	}
	s.ids[i] = e.ID
	return nil
}

func (s *randomSite) group(id uuid.UUID) []uuid.UUID {
	return slices.DeleteFunc(slices.Clone(s.ids), func(e uuid.UUID) bool { return s.rows[e].Group != id })
}

func (s *randomSite) changePerson(t *testing.T) error {
	id := s.pick(s.people)
	e, err := s.content.GetForEdit(t.Context(), id)
	if err != nil {
		return err
	}
	in := content.Input{Type: "person", Slug: e.Slug, Lang: e.Lang, Title: e.Title}
	if e.Type == "person" && s.IntN(3) == 0 {
		in.Type = "post"
	}
	saved, err := s.content.Save(t.Context(), id, in, s.editor, content.SaveOptions{})
	if err != nil || s.IntN(2) == 0 {
		return err
	}
	_, err = s.content.PublishDraft(t.Context(), id, saved.Version, s.editor)
	return err
}

// release pins a few entries of any group, or a whole group that moves to
// another type, mostly with one set of shared values. It publishes them, or
// what can go of them.
func (s *randomSite) release(t *testing.T) error {
	r, err := s.store.Create(t.Context(), "Random", s.editor)
	if err != nil {
		return err
	}
	defer func() {
		if _, err := s.pool.Exec(t.Context(), `DELETE FROM releases WHERE id = $1`, r.ID); err != nil {
			t.Error(err)
		}
	}()
	ids := slices.Concat(s.ids, s.people)
	s.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	ids = ids[:2+s.IntN(4)]
	moved := s.group(s.rows[s.pick(s.ids)].Group)
	same := s.input(s.rows[moved[0]])
	same.Type = []string{"event", "talk"}[s.IntN(2)]
	if s.IntN(3) == 0 {
		moved = nil
	}
	ids = append(slices.Clone(moved), slices.DeleteFunc(ids, func(id uuid.UUID) bool { return slices.Contains(moved, id) })...)
	pins := 0
	for _, id := range ids {
		e := s.rows[id]
		in := s.input(e)
		if slices.Contains(moved, id) && s.IntN(6) > 0 {
			in.Type, in.Lang, in.Fields = same.Type, e.Lang, same.Fields
		}
		person := slices.Contains(s.people, id)
		if person {
			in.Type, in.Lang, in.Fields = []string{"person", "post"}[s.IntN(2)], e.Lang, nil
		}
		// A refused save leaves the entry as it is.
		_, _ = s.content.Save(t.Context(), id, in, s.editor, content.SaveOptions{})
		if _, _, err := s.store.AddEntry(t.Context(), r.ID, id, s.editor); err != nil {
			continue
		}
		pins++
		if person || s.IntN(4) > 0 {
			continue
		}
		if _, err := s.content.Save(t.Context(), id, s.input(e), s.editor, content.SaveOptions{}); err == nil {
			if _, err := s.store.Use(t.Context(), r.ID, id, "pinned", s.editor); err != nil {
				return err
			}
		}
	}
	if pins == 0 {
		return db.ErrNotFound
	}
	// The saves above are writes of their own, each with its events.
	clear(s.events)
	s.check(t, "saves before a release")
	if _, err = s.store.Publish(t.Context(), r.ID, nil, s.editor); err == nil {
		s.done["whole release"]++
		s.wantAsPinned(t, r.ID)
		return nil
	}
	if len(s.events) > 0 {
		t.Errorf("a refused release queued events for %d entries", len(s.events))
	}
	if _, err := s.pool.Exec(t.Context(), `UPDATE releases SET status = 'failed' WHERE id = $1`, r.ID); err != nil {
		return err
	}
	_, skipped, err := s.store.PublishAvailable(t.Context(), r.ID, nil, s.editor)
	if err == nil && len(skipped) > 0 {
		s.done["skip failed"]++
		s.wantAsPinned(t, r.ID)
	}
	return err
}

// wantAsPinned checks that each entry the release published shows the fields it
// was pinned with.
func (s *randomSite) wantAsPinned(t *testing.T, release uuid.UUID) {
	t.Helper()
	rows, err := s.pool.Query(t.Context(), `SELECT e.lang || '/' || e.slug || ' ' || e.fields::text || ', pinned ' || p.fields::text
		FROM release_entries p JOIN entries e ON e.id = p.entry_id
		WHERE p.release_id = $1 AND p.release_status = 'published' AND (e.status <> 'published' OR e.type <> p.type OR e.fields <> p.fields)`, release)
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range wrong {
		t.Errorf("released entry %s", e)
	}
}

func (s *randomSite) check(t *testing.T, step string) {
	t.Helper()
	rows, err := s.pool.Query(t.Context(), `SELECT e.id, e.translation_group, e.type, e.lang, e.slug, e.status, e.fields,
		coalesce(d.type, ''), coalesce(d.lang, ''), d.fields FROM entries e LEFT JOIN entry_drafts d ON d.entry_id = e.id ORDER BY e.id`)
	if err != nil {
		t.Fatal(err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[siteRow])
	if err != nil {
		t.Fatal(err)
	}
	now := make(map[uuid.UUID]siteRow, len(list))
	for _, e := range list {
		now[e.ID] = e
	}
	type values struct {
		Room, Code string
		Speakers   []uuid.UUID
	}
	parse := func(raw json.RawMessage) (v values) {
		if raw != nil {
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
		}
		return v
	}
	shared, codes := map[string]values{}, map[string]uuid.UUID{}
	for _, e := range list {
		v := parse(e.Fields)
		if e.Type == "event" || e.Type == "talk" {
			key := e.Group.String() + e.Type
			if first, ok := shared[key]; ok && (first.Room != v.Room || first.Code != v.Code || !slices.Equal(first.Speakers, v.Speakers)) {
				t.Errorf("%s: %s/%s (%s) has %+v, want %+v like its translations", step, e.Lang, e.Slug, e.Status, v, first)
			}
			shared[key] = v
		}
		for _, used := range []struct{ typ, lang, code string }{{e.Type, e.Lang, v.Code}, {e.DraftType, e.DraftLang, parse(e.DraftFields).Code}} {
			key := used.typ + "/" + used.lang + "/" + used.code
			if other, ok := codes[key]; ok && used.code != "" && other != e.ID {
				t.Errorf("%s: %s/%s and %s both have code %s", step, e.Lang, e.Slug, now[other].Slug, key)
			}
			codes[key] = e.ID
		}
		// A person may become a post later, so a link counts when it is written.
		wantPersons := func(what string, speakers []uuid.UUID) {
			for _, id := range speakers {
				if now[id].Type != "person" {
					t.Errorf("%s: %s of %s/%s was written with a link to a %s", step, what, e.Lang, e.Slug, now[id].Type)
				}
			}
		}
		before := s.rows[e.ID]
		if before.Type != e.Type || string(before.Fields) != string(e.Fields) {
			wantPersons("the entry", v.Speakers)
		}
		// Another shared field can reach a draft that keeps an old link.
		draft := parse(e.DraftFields).Speakers
		if before.DraftType != e.DraftType || !slices.Equal(parse(before.DraftFields).Speakers, draft) {
			wantPersons("the draft", draft)
		}
	}
	for id, got := range s.events {
		if len(got) != 1 {
			t.Errorf("%s: %s/%s got %d events, want at most 1", step, now[id].Lang, now[id].Slug, len(got))
		}
		if e, ok := now[id]; ok && string(got[len(got)-1].StoredFields()) != string(e.Fields) {
			t.Errorf("%s: event of %s/%s has fields %s, want %s", step, e.Lang, e.Slug, got[len(got)-1].StoredFields(), e.Fields)
		}
	}
	s.rows = now
}

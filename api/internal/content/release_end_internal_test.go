package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

// blockersOneByOneTx names the pins to leave out the plain way: it looks at
// every pin again after each step.
func (s *Store) blockersOneByOneTx(ctx context.Context, tx pgx.Tx, pins []releasePin) ([]PublishBlocker, error) {
	groups := make([]uuid.UUID, len(pins))
	for i, p := range pins {
		groups[i] = p.before.TranslationGroup
	}
	now, err := groupStateTx(ctx, tx, groups...)
	if err != nil {
		return nil, err
	}
	refusalsOf := func(going, of []releasePin) (map[uuid.UUID]pinRefusal, error) {
		state, err := s.endState(now, going)
		if err != nil {
			return nil, err
		}
		return s.pinRefusalsTx(ctx, tx, state, of)
	}
	going := slices.Clone(pins)
	for {
		refusals, err := refusalsOf(going, going)
		if err != nil {
			return nil, err
		}
		if len(refusals) == 0 {
			break
		}
		wrong := leftOutNext(going, refusals)
		going = slices.DeleteFunc(going, func(p releasePin) bool { return slices.Contains(wrong, p.EntryID) })
	}
	for {
		var blockers []PublishBlocker
		added := false
		for _, p := range pins {
			if slices.ContainsFunc(going, func(g releasePin) bool { return g.EntryID == p.EntryID }) {
				continue
			}
			with := append(slices.Clone(going), p)
			refusals, err := refusalsOf(with, with)
			if err != nil {
				return nil, err
			}
			if len(refusals) == 0 {
				going, added = with, true
				continue
			}
			reason := refusals[p.EntryID].problem
			for _, g := range going {
				if other, ok := refusals[g.EntryID]; ok && reason == "" {
					reason = "it does not go with another entry of the release: " + other.problem
				}
			}
			blockers = append(blockers, PublishBlocker{EntryID: p.EntryID, Title: p.before.Title, Reason: "cannot go live: " + reason})
		}
		if !added {
			return blockers, nil
		}
	}
}

// leftOutNext is the rule for the next pins to leave out: all that no other pin
// is the cause of, or else one of the first circle, or else the one at the end
// of the first chain.
func leftOutNext(pins []releasePin, refusals map[uuid.UUID]pinRefusal) []uuid.UUID {
	var wrong, chain []uuid.UUID
	for _, p := range pins {
		if refusal, ok := refusals[p.EntryID]; ok && (refusal.because == uuid.Nil || refusal.because == p.EntryID) {
			wrong = append(wrong, p.EntryID)
		}
	}
	for _, p := range pins {
		if _, refused := refusals[p.EntryID]; !refused || len(wrong) > 0 {
			continue
		}
		last, hops := p.EntryID, 0
		for ; hops < len(refusals); hops++ {
			cause := refusals[last].because
			if _, refused := refusals[cause]; !refused {
				break
			}
			last = cause
		}
		if hops == len(refusals) {
			return []uuid.UUID{last}
		}
		if chain == nil {
			chain = []uuid.UUID{last}
		}
	}
	return append(wrong, chain...)
}

// endCase is an entry of a release: what it is now, its working draft and its
// pin. One without a pin only shares a translation group with others.
type endCase struct {
	id, group  uuid.UUID
	lang       string
	status     string
	now, draft version
	pin        *version
}

// pinsTx stores the entries and returns their pins in the order of their ids.
func pinsTx(ctx context.Context, tx pgx.Tx, cases []endCase) ([]releasePin, error) {
	var pins []releasePin
	for i, c := range cases {
		title := fmt.Sprintf("Entry %d", i)
		if _, err := tx.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, fields)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, c.id, c.now.typ, fmt.Sprintf("entry-%d", i), c.lang, c.group, c.status, title, c.now.fields); err != nil {
			return nil, err
		}
		if c.draft.typ != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, fields)
				VALUES ($1, $2, $3, $4, $5, $6)`, c.id, c.draft.typ, fmt.Sprintf("entry-%d", i), c.lang, title, c.draft.fields); err != nil {
				return nil, err
			}
		}
		if c.pin == nil {
			continue
		}
		p := releasePin{PinnedEntry: PinnedEntry{EntryID: c.id, Type: c.pin.typ, Lang: c.lang, Title: title, Fields: c.pin.fields},
			before: Entry{ID: c.id, TranslationGroup: c.group, Title: title}}
		if c.draft.typ != "" && !reflect.DeepEqual(c.draft, *c.pin) {
			p.kept = &draft{in: Input{Type: c.draft.typ, Lang: c.lang, fields: c.draft.fields}}
		}
		pins = append(pins, p)
	}
	return pins, nil
}

func endTestStore(t *testing.T) *Store {
	t.Helper()
	pool := testPool(t)
	linked := []model.Field{
		model.References("links", "person"), model.Text("code").Unique(), model.Text("badge").Unique(),
		model.Text("room").NotTranslatable(), model.Text("seat").Unique().NotTranslatable(), model.Text("role").Required(),
	}
	types := []model.Type{{Key: "post"}, {Key: "person", Fields: []model.Field{model.Text("code").Unique()}}, {Key: "talk", Fields: linked}, {Key: "event", Fields: linked}}
	for i := range types {
		key := types[i].Key
		types[i].Label, types[i].Singular, types[i].Plural, types[i].Icon, types[i].ListColumns = key, key, key+"s", "box", []string{"title"}
	}
	m, err := model.New(types...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	return NewStore(pool, &testdb.Notifier{}).WithModel(m)
}

// inEndTestTx runs f in a transaction that is rolled back.
func (s *Store) inEndTestTx(t *testing.T, f func(tx pgx.Tx) error) {
	t.Helper()
	undo := errors.New("undo")
	err := pgx.BeginFunc(t.Context(), s.pool, func(tx pgx.Tx) error {
		if err := f(tx); err != nil {
			return err
		}
		return undo
	})
	if !errors.Is(err, undo) {
		t.Fatal(err)
	}
}

func fieldsOf(links ...uuid.UUID) json.RawMessage {
	fields, _ := json.Marshal(map[string]any{"role": "Host", "links": links})
	return fields
}

// Two persons become talks that link to each other as persons, and two events
// link to the first of them. Leaving that one out lets the other three go.
func TestReleaseLeavesOutTheOneEntryThatStopsThreeOthers(t *testing.T) {
	s := endTestStore(t)
	ids := []uuid.UUID{{15: 1}, {15: 2}, {15: 3}, {15: 4}}
	var cases []endCase
	for i, id := range ids {
		c := endCase{id: id, group: id, lang: "en", status: "published", now: version{"person", "en", json.RawMessage(`{}`)}, pin: &version{"talk", "en", fieldsOf(ids[0])}}
		switch i {
		case 0:
			c.pin.fields = fieldsOf(ids[1])
		case 2, 3:
			c.now, c.pin.typ = version{"event", "en", fieldsOf()}, "event"
		}
		cases = append(cases, c)
	}
	s.inEndTestTx(t, func(tx pgx.Tx) error {
		pins, err := pinsTx(t.Context(), tx, cases)
		if err != nil {
			return err
		}
		_, blockers, err := s.releaseEndTx(t.Context(), tx, pins)
		if err == nil && (len(blockers) != 1 || blockers[0].EntryID != ids[0]) {
			t.Errorf("left out %+v, want only the first entry", blockers)
		}
		return err
	})
}

// The first entry cannot go, so its translation keeps a seat that a translation
// of the third would get.
func TestReleaseLeavesOutAnEntryWhoseTranslationWouldTakeAUsedValue(t *testing.T) {
	s := endTestStore(t)
	event := func(lang, fields string) version { return version{"event", lang, json.RawMessage(fields)} }
	noRole, seated := event("en", `{"seat":"2"}`), event("en", `{"role":"Host","seat":"1"}`)
	ids := []uuid.UUID{{15: 1}, {15: 2}, {15: 3}, {15: 4}}
	cases := []endCase{
		{id: ids[0], group: ids[0], lang: "en", now: event("en", `{"role":"Host"}`), pin: &noRole},
		{id: ids[1], group: ids[0], lang: "de", now: event("de", `{"role":"Host","seat":"1"}`)},
		{id: ids[2], group: ids[2], lang: "en", now: event("en", `{"role":"Host"}`), pin: &seated},
		{id: ids[3], group: ids[2], lang: "de", now: event("de", `{"role":"Host"}`)},
	}
	for i := range cases {
		cases[i].status = "published"
	}
	s.inEndTestTx(t, func(tx pgx.Tx) error {
		pins, err := pinsTx(t.Context(), tx, cases)
		if err != nil {
			return err
		}
		_, blockers, err := s.releaseEndTx(t.Context(), tx, pins)
		if err == nil && (len(blockers) != 2 || blockers[0].EntryID != ids[0] || blockers[1].EntryID != ids[2]) {
			t.Errorf("left out %+v, want the first and the third entry", blockers)
		}
		return err
	})
}

// A release looks again only at the entries a step can change the answer for.
// It leaves out the same entries, for the same reasons, as looking at all.
func TestReleaseLeavesOutTheSameAsLookingAtEveryEntry(t *testing.T) {
	s := endTestStore(t)
	r := rand.New(rand.NewPCG(887, 892))
	oneIn := func(n int) bool { return r.IntN(n) == 0 }
	left, rounds := map[int]int{}, 300
	for i := range rounds {
		cases := make([]endCase, 3+r.IntN(6))
		for j := range cases {
			cases[j].id = uuid.UUID{14: byte(j + 1), 15: byte(r.IntN(256))}
		}
		content := func(lang string) version {
			v := version{[]string{"person", "talk", "event"}[r.IntN(3)], lang, nil}
			fields := map[string]any{}
			var links []uuid.UUID
			for _, j := range r.Perm(len(cases))[:r.IntN(3)] {
				links = append(links, cases[j].id)
			}
			if v.typ != "person" {
				fields["links"], fields["room"] = links, strconv.Itoa(r.IntN(2))
				if !oneIn(12) {
					fields["role"] = "Host"
				}
				if oneIn(4) {
					fields["badge"] = strconv.Itoa(r.IntN(4))
				}
				if oneIn(3) {
					fields["seat"] = strconv.Itoa(r.IntN(4))
				}
			}
			if oneIn(3) {
				fields["code"] = strconv.Itoa(r.IntN(4))
			}
			v.fields, _ = json.Marshal(fields)
			return v
		}
		for j := range cases {
			c := &cases[j]
			c.group, c.lang, c.status = c.id, "en", []string{"published", "published", "draft"}[r.IntN(3)]
			if j > 0 && cases[j-1].lang == "en" && oneIn(3) {
				c.group, c.lang = cases[j-1].group, "de"
			}
			c.now = content(c.lang)
			if oneIn(2) {
				c.now = version{"person", c.lang, json.RawMessage(`{}`)}
			}
			// Many translations have no pin of their own and follow the one of
			// the entry before, which has their type.
			if c.lang == "de" && oneIn(2) && cases[j-1].pin != nil {
				if !oneIn(4) {
					c.now = content("de")
					c.now.typ = cases[j-1].pin.typ
				}
				continue
			}
			if oneIn(10) {
				continue
			}
			pin := content(c.lang)
			c.pin = &pin
			switch r.IntN(3) {
			case 0:
				c.draft = pin
			case 1:
				c.draft = content(c.lang)
			}
		}
		s.inEndTestTx(t, func(tx pgx.Tx) error {
			pins, err := pinsTx(t.Context(), tx, cases)
			if err != nil {
				return err
			}
			want, err := s.blockersOneByOneTx(t.Context(), tx, pins)
			if err != nil {
				return err
			}
			_, got, err := s.releaseEndTx(t.Context(), tx, pins)
			if err == nil && !reflect.DeepEqual(got, want) {
				t.Errorf("release %d of %d entries leaves out %d, want %d\n got %+v\nwant %+v", i, len(pins), len(got), len(want), got, want)
			}
			left[len(want)]++
			return err
		})
	}
	t.Logf("releases by the number of entries left out: %v", left)
}

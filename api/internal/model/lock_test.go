package model

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func lockWith(t *testing.T, fields ...Field) (*Model, Lock) {
	t.Helper()
	declare := func(key string, fields ...Field) Type {
		return Type{Key: key, Label: key, Singular: key, Plural: key, Icon: "box", ListColumns: []string{"title"}, Fields: fields}
	}
	m, err := New(declare("event", fields...), declare("person"), declare("place"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := m.LockJSON()
	if err != nil {
		t.Fatal(err)
	}
	l, err := ParseLock(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m, l
}

func TestBreaks(t *testing.T) {
	one := func(f Field) []Field { return []Field{f} }
	low, high := Option{Value: "low", Label: "Low"}, Option{Value: "high", Label: "High"}
	for _, tc := range []struct {
		name       string
		before, is []Field
		// want is part of the one break, or "" when the change is safe.
		want string
	}{
		{"nothing changed", one(Text("a").MaxLength(5)), one(Text("a").MaxLength(5)), ""},
		{"field removed", one(Text("a")), nil, `field "a" was removed`},
		{"field added", nil, one(Text("a")), ""},
		{"kind changed", one(Text("a")), one(Number("a")), `field "a" changed from text to number`},
		{"required field added", nil, one(Text("a").Required()), `field "a" is new and required`},
		{"required field with a default added", nil, one(Text("a").Required().Default("x")), ""},
		{"required unique field added", nil, one(Text("a").Required().Unique()), `field "a" is new and required, but has no default: existing entries cannot be saved without it. Drop Required`},
		{"field becomes required", one(Text("a")), one(Text("a").Required()), "is now required without a default"},
		{"required field loses its default", one(Text("a").Required().Default("x")), one(Text("a").Required()), "is now required without a default"},
		{"unique field becomes required", one(Text("a").Unique()), one(Text("a").Unique().Required()), "without a value cannot be saved. Drop Required"},
		{"field with a default becomes required", one(Text("a").Default("x")), one(Text("a").Required().Default("x")), "cleared its default cannot be saved. Drop Required"},
		{"field becomes optional", one(Text("a").Required()), one(Text("a")), ""},
		{"max length lowered", one(Text("a").MaxLength(9)), one(Text("a").MaxLength(5)), "narrower max length (5, was 9)"},
		{"max length added", one(Text("a")), one(Text("a").MaxLength(5)), "narrower max length (5, was none)"},
		{"max length raised", one(Text("a").MaxLength(5)), one(Text("a").MaxLength(9)), ""},
		{"max length dropped", one(Text("a").MaxLength(5)), one(Text("a")), ""},
		{"min length raised", one(Text("a").MinLength(2)), one(Text("a").MinLength(3)), "narrower min length (3, was 2)"},
		{"max lowered", one(Number("a").Max(9)), one(Number("a").Max(8.5)), "narrower max (8.5, was 9)"},
		{"min added", one(Number("a")), one(Number("a").Min(0)), "narrower min (0, was none)"},
		{"min lowered", one(Number("a").Min(2)), one(Number("a").Min(1)), ""},
		{"max items lowered", one(References("a", "person").MaxItems(3)), one(References("a", "person").MaxItems(2)), "narrower max items (2, was 3)"},
		{"min items added", one(References("a", "person")), one(References("a", "person").MinItems(2)), "narrower min items (2, was none)"},
		{"pattern added", one(Text("a")), one(Text("a").Pattern("^x")), "new pattern"},
		{"pattern dropped", one(Text("a").Pattern("^x")), one(Text("a")), ""},
		{"option removed", one(Select("a", low, high)), one(Select("a", low)), `lost the option "high"`},
		{"option added", one(Select("a", low)), one(Select("a", low, high)), ""},
		{"another target type", one(Reference("a", "person")), one(Reference("a", "place")), `links to type "place" instead of "person"`},
		{"one reference to a list", one(Reference("a", "person")), one(References("a", "person")), "between one reference and a list"},
		{"file types narrowed", one(Media("a").AllowedMIMETypes("image/*")), one(Media("a").AllowedMIMETypes("image/png")), "fewer file types"},
		{"file types limited", one(Media("a")), one(Media("a").AllowedMIMETypes("image/*")), "fewer file types"},
		{"file types widened", one(Media("a").AllowedMIMETypes("image/png")), one(Media("a").AllowedMIMETypes("image/*")), ""},
		{"unique added", one(Text("a")), one(Text("a").Unique()), "is now unique"},
		{"no longer translatable", one(Text("a")), one(Text("a").NotTranslatable()), "no longer translatable"},
		{"no longer admin-only", one(Text("a").AdminOnly()), one(Text("a")), "is no longer admin-only"},
		{"renamed and no longer admin-only", one(Text("a").AdminOnly()), one(Text("b").Was("a")), `field "b" is no longer admin-only`},
		{"admin-only added", one(Text("a")), one(Text("a").AdminOnly()), ""},
		{"renamed without Was", one(Text("a")), one(Text("b")), `declare Was("a")`},
		{"renamed with Was", one(Text("a")), one(Text("b").Was("a")), ""},
		{"required field renamed with Was", one(Text("a").Required()), one(Text("b").Required().Was("a")), ""},
		{"renamed and changed", one(Text("a")), one(Number("b").Was("a")), `field "b" changed from text to number`},
		{"Was dropped", one(Text("b").Was("a")), one(Text("b")), `no longer declares Was("a")`},
		{"renamed onto another field", []Field{Text("a"), Text("b")}, one(Text("b").Was("a")), `field "b" takes the values of both "a" and "b"`},
		{"two fields renamed to one", []Field{Text("a"), Text("b")}, one(Text("c").Was("a", "b")), `field "c" takes the values of both "a" and "b"`},
		{"renamed again", one(Text("b").Was("a")), one(Text("c").Was("b", "a")), ""},
		{"renamed again without the first key", one(Text("b").Was("a")), one(Text("c").Was("b")), `no longer declares Was("a")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, lock := lockWith(t, tc.before...)
			m, own := lockWith(t, tc.is...)
			got := m.Breaks(lock)
			switch {
			case tc.want == "" && len(got) != 0:
				t.Errorf("breaks = %q, want none", got)
			case tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want) || !strings.HasPrefix(got[0], `type "event": `)):
				t.Errorf("breaks = %q, want one for type event with %q", got, tc.want)
			}
			if again := m.Breaks(own); len(again) != 0 {
				t.Errorf("breaks after a new lock = %q, want none", again)
			}
		})
	}

	_, lock := lockWith(t)
	m, err := New(Type{Key: "event", Label: "E", Singular: "e", Plural: "e", Icon: "box", ListColumns: []string{"title"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Breaks(lock); len(got) != 2 || !strings.HasPrefix(got[0], `type "person" was removed`) {
		t.Errorf("breaks without two types = %q, want both named", got)
	}
}

func TestLockHoldsWhatTheCheckNeeds(t *testing.T) {
	low, high := Option{Value: "low", Label: "Low"}, Option{Value: "high", Label: "High"}
	lock := func(types ...Type) string {
		t.Helper()
		m, err := New(types...)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := m.LockJSON()
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	person := Type{Key: "person", Label: "People", Singular: "person", Plural: "people", Icon: "user", ListColumns: []string{"title"}}
	got := lock(Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box", ListColumns: []string{"title"},
		Fields: []Field{Text("venue").Required().MaxLength(120).Default("Hall").Was("place", "hall"), Select("level", low, high)}}, person)
	// Another order, other words and switches, and another default.
	same := lock(person, Type{Key: "event", Label: "Meetups", Singular: "meetup", Plural: "meetups", Icon: "calendar", Drafts: true,
		URLPattern: "/events/{slug}", ListColumns: []string{"title", "venue"},
		Fields: []Field{Select("level", high, Option{Value: "low", Label: "Beginner"}).Help("How hard"),
			Text("venue").Label("Where").Searchable().Required().MaxLength(120).Default("Barn").Was("place", "hall")}})
	if got != same {
		t.Errorf("the same rules gave two locks:\n%s\n%s", got, same)
	}
	want := `{"types":[{"key":"event","fields":[` +
		`{"key":"level","kind":"select","required":false,"translatable":true,"unique":false,"admin_only":false,"has_default":false,"options":["high","low"]},` +
		`{"key":"venue","kind":"text","was":["place","hall"],"required":true,"translatable":true,"unique":false,"admin_only":false,"has_default":true,"max_length":120}]},` +
		`{"key":"person","fields":[]}]}`
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(got)); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(compact.String()) != want {
		t.Errorf("lock = %s, want %s", compact.String(), want)
	}
}

func TestParseLockRefusesTheEarlierFormat(t *testing.T) {
	for name, field := range map[string]string{
		"required field with a default": `{"key":"a","kind":"text","required":true,"default":"x"}`,
		"select with options":           `{"key":"a","kind":"select","required":false,"options":[{"value":"low","label":"Low"}]}`,
	} {
		_, err := ParseLock([]byte(`{"types":[{"key":"event","label":"Events","fields":[` + field + `]}]}`))
		if err == nil || !strings.Contains(err.Error(), "earlier format") || !strings.Contains(err.Error(), "sill model lock") {
			t.Errorf("%s: ParseLock = %v, want the earlier format refused with how to write the lock again", name, err)
		}
	}
}

func TestChanges(t *testing.T) {
	_, lock := lockWith(t, Text("a").MaxLength(5), Text("b"))
	m, own := lockWith(t, Text("a").MaxLength(9), Text("c").Was("b"), Text("d"))
	want := []string{`type "event": field "a" has other rules`, `type "event": field "c" is new`, `type "event": field "d" is new`}
	if got := m.Changes(lock); !slices.Equal(got, want) {
		t.Errorf("changes = %q, want %q", got, want)
	}
	if got := m.Changes(own); len(got) != 0 {
		t.Errorf("changes after a new lock = %q, want none", got)
	}
	if got := m.Changes(Lock{Types: lock.Types[:2]}); len(got) != 4 || got[3] != `type "place" is new` {
		t.Errorf("changes with a type the lock lacks = %q, want it named last", got)
	}
}

func TestWasFallsBackAndMoves(t *testing.T) {
	typ := typeWith(t, Text("place").Required().Was("venue", "hall"), Text("memo"))
	for stored, want := range map[string]string{
		`{"venue":"Barn"}`:                 `{"place":"Barn"}`,
		`{"hall":"Barn"}`:                  `{"place":"Barn"}`,
		`{"place":"New","venue":"Barn"}`:   `{"place":"New"}`,
		`{"venue":"Latest","hall":"Barn"}`: `{"place":"Latest"}`,
	} {
		if got := encode(t, typ.Visible(parse(t, stored))); got != want {
			t.Errorf("Visible(%s) = %s, want %s", stored, got, want)
		}
		saved, err := typ.Resolve(typ.Merge(parse(t, stored), Values{"memo": json.RawMessage(`"x"`)}))
		if err != nil {
			t.Fatal(err)
		}
		if got := encode(t, saved); got != strings.Replace(want, "{", `{"memo":"x",`, 1) {
			t.Errorf("a save over %s stores %s, want only the new key", stored, got)
		}
	}
}

func TestWasRefusesKeysInUse(t *testing.T) {
	for want, fields := range map[string][]Field{
		`Was("b") names a field the type still declares`: {Text("a").Was("b"), Text("b")},
		`Was("a") names a field the type still declares`: {Text("a").Was("a")},
		`Was("old") is declared twice`:                   {Text("a").Was("old"), Text("b").Was("old")},
		`Was("Old") is not a field key`:                  {Text("a").Was("Old")},
	} {
		_, err := New(Type{Key: "event", Label: "E", Singular: "e", Plural: "e", Icon: "box", ListColumns: []string{"title"}, Fields: fields})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("New error = %v, want %s", err, want)
		}
	}
}

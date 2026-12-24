package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// typeWith declares a type "thing" with these fields and "other", a type a
// reference can point at.
func typeWith(t *testing.T, fields ...Field) TypeDef {
	t.Helper()
	m, err := New(
		Type{Key: "thing", Label: "Things", Singular: "thing", Plural: "things", Icon: "box", ListColumns: []string{"title"}, Fields: fields},
		Type{Key: "other", Label: "Others", Singular: "other", Plural: "others", Icon: "box", ListColumns: []string{"title"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	typ, _ := m.Type("thing")
	return typ
}

func parse(t *testing.T, raw string) Values {
	t.Helper()
	v, err := ParseValues(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func encode(t *testing.T, v Values) string {
	t.Helper()
	raw, err := v.JSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestValuesOfEachKind(t *testing.T) {
	const id = "0190a5b0-0000-7000-8000-000000000001"
	opts := []Option{{Value: "a", Label: "A"}, {Value: "b", Label: "B"}}
	for _, tc := range []struct {
		name  string
		field Field
		value string
		// want is the stored value, or the start of the refusal.
		want    string
		refused bool
	}{
		{"text", Text("f").MaxLength(3), `"héé"`, `"héé"`, false},
		{"text over the limit", Text("f").MaxLength(3), `"abcd"`, "F must be at most 3 characters long", true},
		{"text under the limit", Text("f").MinLength(3), `"ab"`, "F must be at least 3 characters long", true},
		{"text with a line break", Text("f"), `"a\nb"`, "F must be one line", true},
		{"text off the pattern", Text("f").Pattern("^[a-z]+$"), `"A1"`, "F does not match the pattern", true},
		{"text as a number", Text("f"), `4`, "F must be text", true},
		{"text with U+0000", Text("f"), `"a\u0000"`, "F must be valid text", true},
		{"blank text", Text("f"), `"  "`, `null`, false},
		{"textarea", Textarea("f"), `"a\nb"`, `"a\nb"`, false},
		{"number", Number("f").Min(1).Max(5), `4.5`, `4.5`, false},
		{"zero", Number("f"), `0`, `0`, false},
		{"largest exact integer", Number("f"), `9007199254740992`, `9007199254740992`, false},
		{"integer past the exact ones", Number("f"), `9007199254740993`, "F has more digits", true},
		{"decimal with too many digits", Number("f"), `0.12345678901234567891`, "F has more digits", true},
		{"number too small to keep", Number("f"), `1e-400`, "F has more digits", true},
		{"number too large", Number("f"), `1e400`, "F must be a number", true},
		{"decimal as it was sent", Number("f"), `19.90`, `19.90`, false},
		{"number below the minimum", Number("f").Min(1), `0`, "F must be at least 1", true},
		{"number above the maximum", Number("f").Max(5), `6`, "F must be at most 5", true},
		{"number as text", Number("f"), `"4"`, "F must be a number", true},
		{"boolean", Boolean("f"), `false`, `false`, false},
		{"boolean as text", Boolean("f"), `"false"`, "F must be true or false", true},
		{"date", Date("f"), `"2027-02-28"`, `"2027-02-28"`, false},
		{"date that does not exist", Date("f"), `"2027-02-30"`, "F must be a date", true},
		{"datetime", DateTime("f"), `"2027-02-28T09:00:00+02:00"`, `"2027-02-28T09:00:00+02:00"`, false},
		{"datetime without a zone", DateTime("f"), `"2027-02-28T09:00:00"`, "F must be a time", true},
		{"select", Select("f", opts...), `"a"`, `"a"`, false},
		{"select outside its options", Select("f", opts...), `"c"`, `F must be one of the options`, true},
		{"multiselect", Multiselect("f", opts...), `["b","a"]`, `["b","a"]`, false},
		{"empty multiselect", Multiselect("f", opts...), `[]`, `null`, false},
		{"multiselect outside its options", Multiselect("f", opts...), `["a","c"]`, `F has a value that is not one of the options`, true},
		{"multiselect with a repeat", Multiselect("f", opts...), `["a","a"]`, `F lists a value twice`, true},
		{"multiselect with too few", Multiselect("f", opts...).MinItems(2), `["a"]`, "F must have at least 2 items", true},
		{"multiselect with too many", Multiselect("f", opts...).MaxItems(1), `["a","b"]`, "F must have at most 1 item", true},
		{"multiselect as text", Multiselect("f", opts...), `"a"`, "F must be a list", true},
		{"url", URL("f"), `"https://example.com/a?b=1"`, `"https://example.com/a?b=1"`, false},
		{"url with another scheme", URL("f"), `"javascript:alert(1)"`, "F must be an absolute http or https URL", true},
		{"relative url", URL("f"), `"/a"`, "F must be an absolute http or https URL", true},
		{"email", Email("f"), `"a@example.com"`, `"a@example.com"`, false},
		{"email with a name", Email("f"), `"A <a@example.com>"`, "F must be an email address", true},
		{"media", Media("f"), `"` + strings.ToUpper(id) + `"`, `"` + id + `"`, false},
		{"media that is no id", Media("f"), `"cover.png"`, "F must be an id", true},
		{"reference", Reference("f", "other"), `"` + id + `"`, `"` + id + `"`, false},
		{"references", References("f", "other"), `["` + id + `"]`, `["` + id + `"]`, false},
		{"references with a repeat", References("f", "other"), `["` + id + `","` + strings.ToUpper(id) + `"]`, "F lists a value twice", true},
		{"one reference given a list", Reference("f", "other"), `["` + id + `"]`, "F must be text", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := typeWith(t, tc.field).Check(Values{"f": json.RawMessage(tc.value)})
			if tc.refused {
				var ve ValueError
				if !errors.As(err, &ve) || ve.Key != "f" || !strings.HasPrefix(ve.Msg, tc.want) {
					t.Fatalf("Check(%s) = %v, %#v, want a refusal of f: %s", tc.value, got, err, tc.want)
				}
				return
			}
			if err != nil || string(got["f"]) != tc.want {
				t.Fatalf("Check(%s) = %s, %v, want %s", tc.value, got["f"], err, tc.want)
			}
		})
	}
}

func TestMergeAndResolve(t *testing.T) {
	typ := typeWith(t, Text("venue").Required(), Text("memo"), Select("level", Option{"low", "Low"}, Option{"high", "High"}).Default("low"))
	for _, tc := range []struct{ name, stored, changes, want string }{
		{"new entry takes the default", `{}`, `{"venue":"Hall"}`, `{"level":"low","venue":"Hall"}`},
		{"a key left out keeps its value", `{"venue":"Hall","memo":"x","level":"high"}`, `{"venue":"Barn"}`, `{"level":"high","memo":"x","venue":"Barn"}`},
		{"null clears", `{"venue":"Hall","memo":"x"}`, `{"memo":null}`, `{"level":"low","venue":"Hall"}`},
		{"a cleared default stays cleared", `{"venue":"Hall","level":null}`, `{}`, `{"level":null,"venue":"Hall"}`},
		{"a value the code no longer declares is kept", `{"venue":"Hall","gone":1}`, `{"memo":"y"}`, `{"gone":1,"level":"low","memo":"y","venue":"Hall"}`},
		{"required cannot be cleared", `{"venue":"Hall"}`, `{"venue":null}`, "Venue is required"},
		{"required cannot be missing", `{}`, `{"memo":"y"}`, "Venue is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := typ.Resolve(typ.Merge(parse(t, tc.stored), parse(t, tc.changes)))
			if err != nil {
				if err.Error() != tc.want {
					t.Fatalf("error = %v, want %s", err, tc.want)
				}
				return
			}
			if s := encode(t, got); s != tc.want {
				t.Fatalf("stored = %s, want %s", s, tc.want)
			}
		})
	}
	if _, err := typ.Check(parse(t, `{"nope":1}`)); err == nil || err.Error() != `"nope" is not a field of type thing` {
		t.Errorf("undeclared key error = %v", err)
	}
}

func TestCarryBetweenTypes(t *testing.T) {
	from := typeWith(t, Text("open"), Text("hidden").AdminOnly(), Text("tier").AdminOnly().Was("level"), Text("only_here"))
	to := typeWith(t, Text("open"), Text("hidden"), Text("level"), Text("tier").AdminOnly(), Text("gone"))
	stored := parse(t, `{"open":"a","hidden":"b","level":"c","only_here":"d","gone":"e"}`)
	if got, want := encode(t, to.Carry(from, stored)), `{"open":"a","tier":"c"}`; got != want {
		t.Errorf("Carry = %s, want %s", got, want)
	}
	if got := encode(t, to.Carry(TypeDef{}, stored)); got != `{}` {
		t.Errorf("Carry from a type the model does not have = %s, want {}", got)
	}
}

func TestVisibleNeverFails(t *testing.T) {
	typ := typeWith(t, Number("seats"), Text("memo").AdminOnly(), Boolean("open").Default(true))
	seen := typ.Visible(parse(t, `{"seats":"many","memo":"x","gone":1}`))
	if got, want := encode(t, seen), `{"memo":"x","open":true,"seats":"many"}`; got != want {
		t.Errorf("Visible = %s, want %s", got, want)
	}
	if got, want := encode(t, typ.WithoutAdminOnly(seen)), `{"open":true,"seats":"many"}`; got != want {
		t.Errorf("WithoutAdminOnly = %s, want %s", got, want)
	}
}

// PostgreSQL writes a stored 1e3 as 1000, and the text must not depend on it.
func TestSearchTextOfNumberIgnoresItsForm(t *testing.T) {
	typ := typeWith(t, Number("seats").Searchable())
	for _, sent := range []string{`1e3`, `1000`, `1000.0`} {
		if public, _ := typ.SearchText(Values{"seats": json.RawMessage(sent)}); public != "1000" {
			t.Errorf("SearchText of %s = %q, want 1000", sent, public)
		}
	}
}

func TestSearchTextKeepsAdminOnlyApart(t *testing.T) {
	typ := typeWith(t, Text("venue").Searchable(), Text("memo"), Text("secret").Searchable().AdminOnly(),
		Select("level", Option{"low", "Beginner"}).Searchable())
	public, admin := typ.SearchText(parse(t, `{"venue":"Hall","memo":"plain","secret":"hidden","level":"low"}`))
	if public != "Hall Beginner" || admin != "hidden" {
		t.Errorf("SearchText = %q, %q, want the venue and option label, then the admin-only text", public, admin)
	}
}

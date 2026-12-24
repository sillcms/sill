package entryviews_test

import (
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/entryviews"
	"gocms/api/internal/model"
)

// encoding/json matches keys case-insensitively, so a config key must be
// checked against the declared names before decoding.
func TestParseConfigKeysAreCaseSensitive(t *testing.T) {
	for _, cfg := range []string{
		`{"STATUS":"published"}`,
		`{"Status":"published"}`,
		`{"Columns":[{"id":"author","shown":true}]}`,
		`{"columns":[{"ID":"author","Shown":true}]}`,
	} {
		if _, err := entryviews.ParseConfig([]byte(cfg), content.DeclaredModel()); err == nil {
			t.Errorf("ParseConfig(%s) accepted, want an error", cfg)
		}
	}
	if _, err := entryviews.ParseConfig([]byte(`{"status":"published","columns":[{"id":"author","shown":true}]}`), content.DeclaredModel()); err != nil {
		t.Errorf("exact keys refused: %v", err)
	}
}

func TestParseConfigFollowsTheContentModel(t *testing.T) {
	declare := func(key string, fields ...model.Field) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", ListColumns: []string{"title"}, Fields: fields}
	}
	m, err := model.New(declare("post"), declare("event", model.Date("starts_on").Sortable(), model.Text("venue")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entryviews.ParseConfig([]byte(`{"type":"event","sort":"-fields.starts_on","columns":[{"id":"venue","shown":true},{"id":"stage","shown":false}]}`), m); err != nil {
		t.Errorf("a view of the event list was refused: %v", err)
	}
	for _, cfg := range []string{
		`{"type":"recipe"}`,
		`{"type":"event","sort":"fields.venue"}`,
		`{"sort":"fields.starts_on"}`,
		`{"type":"post","columns":[{"id":"venue","shown":true}]}`,
	} {
		if _, err := entryviews.ParseConfig([]byte(cfg), m); err == nil {
			t.Errorf("ParseConfig(%s) accepted, want an error", cfg)
		}
	}
}

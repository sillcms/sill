package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/emailsettings"
	"gocms/api/internal/testdb"
)

func dataMap(t *testing.T, out []byte) map[string]any {
	t.Helper()
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return body.Data
}

func TestEmailChangesNameTheirAuthor(t *testing.T) {
	app, pool, _, _ := newEmailApp(t)
	admin := testdb.User(t, pool, "administrator")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET name = 'Ada Admin', email = 'ada@example.com' WHERE id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	// adminToken belongs to the first administrator newApp made; make the writes
	// with a token of this one, as a client of the API does.
	actor := issue(t, auth.NewStore(pool), admin, auth.NewToken{Name: "settings writer"})
	reader := issue(t, auth.NewStore(pool), admin, auth.NewToken{Name: "settings reader", Scopes: []string{"settings:manage"}})

	status, out := request(t, app, http.MethodPut, emailBase, actor, `{"sender_name":"News"}`)
	if status != http.StatusOK {
		t.Fatalf("save sender = %d %s", status, out)
	}
	saved := dataMap(t, out)
	if saved["updated_by_name"] != "Ada Admin" || saved["updated_by_email"] != "ada@example.com" {
		t.Fatalf("saved sender names its author as %v / %v", saved["updated_by_name"], saved["updated_by_email"])
	}
	status, out = request(t, app, http.MethodGet, emailBase, reader, "")
	if status != http.StatusOK {
		t.Fatalf("read sender = %d %s", status, out)
	}
	read := dataMap(t, out)
	email, hasEmail := read["updated_by_email"]
	if read["updated_by_name"] != "Ada Admin" || !hasEmail || email != nil {
		t.Fatalf("a reader without users:manage gets author %v and email %v (present %v)", read["updated_by_name"], email, hasEmail)
	}

	status, out = putText(t, app, "invite", actor, emailsettings.TextInput{Subject: "Our invitation", Text: "Join us: {link}"})
	if status != http.StatusOK {
		t.Fatalf("save text = %d %s", status, out)
	}
	text := dataMap(t, out)
	if text["updated_by_name"] != "Ada Admin" || text["updated_by_email"] != "ada@example.com" {
		t.Fatalf("saved text names its author as %v / %v", text["updated_by_name"], text["updated_by_email"])
	}
	editedAt, _ := text["updated_at"].(string)
	status, out = request(t, app, http.MethodDelete, emailBase+"/texts/invite?updated_at="+url.QueryEscape(editedAt), actor, "")
	if status != http.StatusOK {
		t.Fatalf("restore text = %d %s", status, out)
	}
	restored := dataMap(t, out)
	restoredAt, _ := restored["updated_at"].(string)
	if restored["edited"] != false || restoredAt == "" || restoredAt == time.Unix(0, 0).UTC().Format(time.RFC3339) || restored["updated_by_name"] != "Ada Admin" {
		t.Fatalf("restored text = edited %v at %v by %v", restored["edited"], restored["updated_at"], restored["updated_by_name"])
	}
	if restored["subject"] == "Our invitation" {
		t.Fatalf("the edited subject survived the restore: %v", restored["subject"])
	}
}

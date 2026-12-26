package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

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

// The list reads the author from the database; the answer to a write names its caller.
func checkStoredTextAuthor(t *testing.T, app *fiber.App, token string, name, email any) {
	t.Helper()
	status, out := request(t, app, http.MethodGet, emailBase+"/texts", token, "")
	if status != http.StatusOK {
		t.Fatalf("read texts = %d %s", status, out)
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		t.Fatal(err)
	}
	for _, text := range body.Data {
		if text["key"] == "invite" {
			if text["updated_by_name"] != name || text["updated_by_email"] != email {
				t.Fatalf("stored author = %v / %v, want %v / %v", text["updated_by_name"], text["updated_by_email"], name, email)
			}
			return
		}
	}
	t.Fatal("the invitation is not in the list")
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
	second := testdb.User(t, pool, "administrator")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET name = 'Rae Restorer', email = 'rae@example.com' WHERE id = $1`, second); err != nil {
		t.Fatal(err)
	}
	restorer := issue(t, auth.NewStore(pool), second, auth.NewToken{Name: "text restorer"})
	reader := issue(t, auth.NewStore(pool), admin, auth.NewToken{Name: "settings and entries reader", Scopes: []string{"settings:manage", "entries:read"}})
	settingsOnly := issue(t, auth.NewStore(pool), admin, auth.NewToken{Name: "settings reader", Scopes: []string{"settings:manage"}})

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
	status, out = request(t, app, http.MethodGet, emailBase, settingsOnly, "")
	alone := dataMap(t, out)
	for _, field := range []string{"updated_by_name", "updated_by_email"} {
		if value, has := alone[field]; status != http.StatusOK || !has || value != nil {
			t.Fatalf("a reader of settings alone = %d with %s %v (present %v), want null", status, field, value, has)
		}
	}

	status, out = putText(t, app, "invite", actor, emailsettings.TextInput{Subject: "Our invitation", Text: "Join us: {link}"})
	if status != http.StatusOK {
		t.Fatalf("save text = %d %s", status, out)
	}
	text := dataMap(t, out)
	if text["updated_by_name"] != "Ada Admin" || text["updated_by_email"] != "ada@example.com" {
		t.Fatalf("saved text names its author as %v / %v", text["updated_by_name"], text["updated_by_email"])
	}
	checkStoredTextAuthor(t, app, actor, "Ada Admin", "ada@example.com")
	checkStoredTextAuthor(t, app, reader, "Ada Admin", nil)
	checkStoredTextAuthor(t, app, settingsOnly, nil, nil)
	editedAt, _ := text["updated_at"].(string)
	status, out = request(t, app, http.MethodDelete, emailBase+"/texts/invite?updated_at="+url.QueryEscape(editedAt), restorer, "")
	if status != http.StatusOK {
		t.Fatalf("restore text = %d %s", status, out)
	}
	restored := dataMap(t, out)
	restoredAt, _ := restored["updated_at"].(string)
	if restored["edited"] != false || restoredAt == "" || restoredAt == time.Unix(0, 0).UTC().Format(time.RFC3339) || restored["updated_by_name"] != "Rae Restorer" {
		t.Fatalf("restored text = edited %v at %v by %v", restored["edited"], restored["updated_at"], restored["updated_by_name"])
	}
	if restored["subject"] == "Our invitation" {
		t.Fatalf("the edited subject survived the restore: %v", restored["subject"])
	}
	checkStoredTextAuthor(t, app, actor, "Rae Restorer", "rae@example.com")
	checkStoredTextAuthor(t, app, reader, "Rae Restorer", nil)
}

// A server from before migration 167 still runs during an upgrade. It saves a text
// without the columns that the migration added.
func TestATextSavedByAnOlderServerIsInUse(t *testing.T) {
	app, pool, _, _ := newEmailApp(t)
	admin := testdb.User(t, pool, "administrator")
	actor := issue(t, auth.NewStore(pool), admin, auth.NewToken{Name: "settings writer"})
	if status, out := putText(t, app, "invite", actor, emailsettings.TextInput{Subject: "Our invitation", Text: "Join us: {link}"}); status != http.StatusOK {
		t.Fatalf("save text = %d %s", status, out)
	}
	if status, out := request(t, app, http.MethodDelete, emailBase+"/texts/invite", actor, ""); status != http.StatusOK {
		t.Fatalf("restore text = %d %s", status, out)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE email_texts SET subject = 'Come in', text = 'Here: {link}', updated_at = now() WHERE key = 'invite'`); err != nil {
		t.Fatal(err)
	}
	checkStoredTextAuthor(t, app, actor, nil, nil)
	status, out := request(t, app, http.MethodDelete, emailBase+"/texts/invite?updated_at=1970-01-01T00:00:00Z", actor, "")
	if status != http.StatusConflict {
		t.Fatalf("restore by someone who read the built-in text = %d %s, want 409", status, out)
	}
	if status, out = request(t, app, http.MethodDelete, emailBase+"/texts/invite", actor, ""); status != http.StatusOK || dataMap(t, out)["subject"] == "Come in" {
		t.Fatalf("restore text = %d %s, want the built-in text", status, out)
	}
	if status, out = request(t, app, http.MethodGet, emailBase+"/previews", adminToken, ""); status != http.StatusOK || strings.Contains(string(out), "Come in") {
		t.Fatalf("previews after the restore = %d %s, want the built-in text", status, out)
	}
}

func TestTheTextOfAnOlderServerGoesOut(t *testing.T) {
	app, pool, _, _ := newEmailApp(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO email_texts (key, subject, text, edited) VALUES ('invite', 'Come in', 'Here: {link}', false)`); err != nil {
		t.Fatal(err)
	}
	status, out := request(t, app, http.MethodGet, emailBase+"/previews", adminToken, "")
	if status != http.StatusOK || !strings.Contains(string(out), "Come in") {
		t.Fatalf("previews = %d, want the saved subject in %s", status, out)
	}
}

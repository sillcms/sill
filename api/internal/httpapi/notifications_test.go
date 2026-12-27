package httpapi

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/notifications"
	"gocms/api/internal/testdb"
)

func TestNotificationsAPI(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	store := notifications.NewStore(pool, "https://admin.example.test")
	app := New(Deps{Pool: pool, Auth: authStore, Notifications: store})
	user := func() (uuid.UUID, string) {
		t.Helper()
		u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Bell", auth.RoleContributor)
		if err != nil {
			t.Fatalf("create user: %v", err)
		}
		tok, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		return u.ID, tok
	}
	me, token := user()
	other, otherToken := user()
	for i := range 3 {
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			_, err := store.Notify(ctx, tx, me, notifications.New{Event: notifications.EventTokenExpiring, Title: "n" + string(rune('0'+i))})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	var otherID uuid.UUID
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := store.Notify(ctx, tx, other, notifications.New{Event: notifications.EventTokenExpiring, Title: "theirs"}); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT id FROM notifications WHERE user_id = $1`, other).Scan(&otherID)
	}); err != nil {
		t.Fatal(err)
	}

	list := func(tok, query string) notifications.Page {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, "/api/v1/admin/notifications"+query, tok, nil)
		if status != fiber.StatusOK {
			t.Fatalf("list%s = %d %s", query, status, raw)
		}
		var out struct{ Data notifications.Page }
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return out.Data
	}
	page := list(token, "?limit=2")
	if len(page.Items) != 2 || page.UnreadCount != 3 || page.Items[0].Title != "n2" {
		t.Fatalf("first page = %+v, want the 2 newest of 3 unread", page)
	}
	if status, _ := apiRequest(t, app, http.MethodGet, "/api/v1/admin/notifications?unread=maybe", token, nil); status != fiber.StatusBadRequest {
		t.Fatalf("unread=maybe = %d, want 400", status)
	}

	markBody := map[string]any{"ids": []uuid.UUID{page.Items[0].ID, otherID}}
	status, raw := apiRequest(t, app, http.MethodPatch, "/api/v1/admin/notifications", token, markBody)
	if status != fiber.StatusOK {
		t.Fatalf("mark read = %d %s", status, raw)
	}
	var marked struct {
		Data struct {
			UnreadCount int `json:"unread_count"`
		}
	}
	if err := json.Unmarshal(raw, &marked); err != nil || marked.Data.UnreadCount != 2 {
		t.Fatalf("mark read answered %s, want unread_count 2", raw)
	}
	if got := list(otherToken, "").UnreadCount; got != 1 {
		t.Fatalf("another user's notification was marked read: their unread = %d, want 1", got)
	}
	if got := list(token, "?unread=true"); len(got.Items) != 2 {
		t.Fatalf("unread filter returned %d, want 2", len(got.Items))
	}
	if status, _ := apiRequest(t, app, http.MethodPatch, "/api/v1/admin/notifications", token, map[string]any{}); status != fiber.StatusUnprocessableEntity {
		t.Fatalf("empty mark body = %d, want 422", status)
	}
	if status, _ := apiRequest(t, app, http.MethodPatch, "/api/v1/admin/notifications", token, map[string]any{"all": true}); status != fiber.StatusOK {
		t.Fatalf("mark all = %d, want 200", status)
	}
	if got := list(token, "").UnreadCount; got != 0 {
		t.Fatalf("unread after mark all = %d, want 0", got)
	}
}

func TestNotificationPreferencesAPI(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	authStore := auth.NewStore(pool)
	app := New(Deps{Pool: pool, Auth: authStore, Notifications: notifications.NewStore(pool, "https://admin.example.test")})
	u, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Prefs", auth.RoleContributor)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := authStore.CreateToken(ctx, u.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/admin/me/notification-preferences"
	get := func() notifications.Preferences {
		t.Helper()
		status, raw := apiRequest(t, app, http.MethodGet, path, token, nil)
		if status != fiber.StatusOK {
			t.Fatalf("get = %d %s", status, raw)
		}
		var out struct{ Data notifications.Preferences }
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.Data
	}
	defaults := notifications.Preferences{EmailEnabled: true, Events: map[string]bool{notifications.EventTokenExpiring: true, notifications.EventDraftsDigest: false}}
	if got := get(); !reflect.DeepEqual(got, defaults) {
		t.Fatalf("unsaved = %+v, want %+v", got, defaults)
	}
	want := notifications.Preferences{
		EmailEnabled: true,
		Events:       map[string]bool{notifications.EventTokenExpiring: false, notifications.EventDraftsDigest: true},
		QuietHours:   &notifications.QuietHours{Start: "22:00", End: "07:00", TimeZone: "Asia/Jerusalem"},
	}
	if status, raw := apiRequest(t, app, http.MethodPut, path, token, want); status != fiber.StatusOK {
		t.Fatalf("put = %d %s", status, raw)
	}
	if got := get(); !reflect.DeepEqual(got, want) {
		t.Fatalf("saved = %+v %+v, want %+v %+v", got, got.QuietHours, want, want.QuietHours)
	}
	status, raw := apiRequest(t, app, http.MethodPut, path, token, map[string]any{"quiet_hours": map[string]string{"start": "9am", "end": "17:00"}})
	if status != fiber.StatusUnprocessableEntity {
		t.Fatalf("bad quiet hours = %d %s, want 422", status, raw)
	}
	if got := get(); !reflect.DeepEqual(got, want) {
		t.Fatalf("rejected put changed preferences to %+v", got)
	}

	// A token with chosen scopes may change the rest, but not these choices.
	scoped, _, err := authStore.IssueToken(ctx, u.ID, auth.Credential{}, auth.NewToken{Name: "scoped", Scopes: []string{string(auth.CapPreferencesManageOwn)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []map[string]any{
		{"events": map[string]bool{notifications.EventDraftsDigest: false}},
		{"email_enabled": false},
		{"quiet_hours": nil},
	} {
		status, raw = apiRequest(t, app, http.MethodPut, path, scoped, body)
		if status != fiber.StatusForbidden || !strings.Contains(string(raw), "scoped tokens cannot change email_enabled, quiet_hours or the drafts.digest event") {
			t.Fatalf("scoped token sending %v = %d %s, want 403", body, status, raw)
		}
	}
	if status, raw := apiRequest(t, app, http.MethodPut, path, scoped, map[string]any{"email_enabled": true}); status != fiber.StatusOK {
		t.Fatalf("scoped token saving the rest = %d %s, want 200", status, raw)
	}
	want.Events[notifications.EventTokenExpiring] = true
	if got := get(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after the scoped token's save = %+v, want %+v", got, want)
	}
}

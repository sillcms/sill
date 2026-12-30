package webhooks

import (
	"encoding/json"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestWebhookURLUsesTheEncodedSpellingOfAUnicodeAddress(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := testStore(t, pool, false)
	createEndpoint(t, store, "https://a.example.test/hook", content.EventPublished)
	notifier := NewNotifier(insertOnlyClient(t, pool), "https://site.example.test/")
	entries := content.NewStore(pool, noopPublic{}).WithEntryEvents(notifier)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	in := content.Input{Type: "post", Slug: "معلومات-الزوار", Lang: "en", Title: "Arabic", Body: json.RawMessage(`[]`)}
	entry, err := entries.Create(ctx, in, editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entries.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatal(err)
	}
	got := deliveries(t, pool)
	if len(got) != 1 {
		t.Fatalf("publish queued %d deliveries, want 1", len(got))
	}
	want := "https://site.example.test/blog/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1/"
	if got[0].Payload["url"] != want {
		t.Errorf("payload url = %v, want %s", got[0].Payload["url"], want)
	}
}

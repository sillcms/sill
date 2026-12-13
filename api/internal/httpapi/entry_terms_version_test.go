package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/terms"
)

type entryTermsBody struct {
	Data    []terms.Term `json:"data"`
	Version string       `json:"version"`
}

func decodeEntryTerms(t *testing.T, raw []byte) entryTermsBody {
	t.Helper()
	var out entryTermsBody
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode entry terms: %v (%s)", err, raw)
	}
	return out
}

func termIDs(list []terms.Term) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, t := range list {
		out[t.ID] = true
	}
	return out
}

// Two tabs read the same terms, then each adds a different tag. The second
// write is refused with 409 and the first tab's tag stays; retried from a
// fresh read, both tags are kept.
func TestEntryTermsWriteRefusesStaleVersion(t *testing.T) {
	app, pool := testApp(t)
	ctx := context.Background()
	authStore := auth.NewStore(pool)
	editor, err := authStore.CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	token, _, err := authStore.CreateToken(ctx, editor.ID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	var tags [2]terms.Term
	for i := range tags {
		status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/terms", token,
			map[string]any{"taxonomy": "tag", "lang": "en", "slug": termSlug("tab-tag"), "name": "Tab tag"})
		if status != fiber.StatusCreated {
			t.Fatalf("create tag status = %d body %s", status, raw)
		}
		tags[i] = decodeData[terms.Term](t, raw)
	}
	status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", token,
		map[string]any{"type": "post", "slug": termSlug("tabs"), "lang": "en", "title": "Two tabs"})
	if status != fiber.StatusCreated {
		t.Fatalf("create entry status = %d body %s", status, raw)
	}
	path := "/api/v1/admin/entries/" + decodeData[content.Entry](t, raw).ID.String() + "/terms"

	status, raw = apiRequest(t, app, http.MethodGet, path, token, nil)
	if status != fiber.StatusOK {
		t.Fatalf("read terms status = %d body %s", status, raw)
	}
	base := decodeEntryTerms(t, raw).Version
	if base == "" {
		t.Fatalf("read terms has no version: %s", raw)
	}

	status, raw = apiRequest(t, app, http.MethodPut, path, token,
		map[string]any{"term_ids": []string{tags[0].ID.String()}, "version": base})
	if status != fiber.StatusOK {
		t.Fatalf("first write status = %d body %s, want 200", status, raw)
	}
	first := decodeEntryTerms(t, raw)
	if first.Version == "" || first.Version == base {
		t.Fatalf("first write version = %q, want a new one (base %q)", first.Version, base)
	}

	status, raw = apiRequest(t, app, http.MethodPut, path, token,
		map[string]any{"term_ids": []string{tags[1].ID.String()}, "version": base})
	if status != fiber.StatusConflict {
		t.Fatalf("second write status = %d body %s, want 409", status, raw)
	}

	status, raw = apiRequest(t, app, http.MethodGet, path, token, nil)
	if status != fiber.StatusOK {
		t.Fatalf("reread status = %d body %s", status, raw)
	}
	now := decodeEntryTerms(t, raw)
	if got := termIDs(now.Data); len(got) != 1 || !got[tags[0].ID] {
		t.Fatalf("terms after refused write = %+v, want only the first tab's tag", now.Data)
	}
	if now.Version != first.Version {
		t.Fatalf("reread version = %q, want %q", now.Version, first.Version)
	}

	status, raw = apiRequest(t, app, http.MethodPut, path, token,
		map[string]any{"term_ids": []string{tags[0].ID.String(), tags[1].ID.String()}, "version": now.Version})
	if status != fiber.StatusOK {
		t.Fatalf("retried write status = %d body %s, want 200", status, raw)
	}
	if got := termIDs(decodeEntryTerms(t, raw).Data); len(got) != 2 || !got[tags[0].ID] || !got[tags[1].ID] {
		t.Fatalf("terms after retry = %s, want both tags", raw)
	}

	// A write without a version replaces the set as before.
	status, raw = apiRequest(t, app, http.MethodPut, path, token, map[string]any{"term_ids": []string{}})
	if status != fiber.StatusOK {
		t.Fatalf("unversioned write status = %d body %s, want 200", status, raw)
	}
}

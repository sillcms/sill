package httpapi

import (
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
)

type entryHarness struct {
	app  *fiber.App
	pool *pgxpool.Pool
	slug string
}

// TestEntryOwnershipTable writes one entry as an author, then has that author,
// another author, a contributor, an editor and an administrator try each
// write on it. It goes through the per-row owner checks the route guard test
// cannot reach, because that test uses ids that do not exist.
func TestEntryOwnershipTable(t *testing.T) {
	const (
		ok        = http.StatusOK
		noContent = http.StatusNoContent
		denied    = http.StatusForbidden
	)
	actors := []struct {
		name string
		role string
		own  bool
	}{
		{"owner author", "author", true},
		{"other author", "author", false},
		{"other contributor", "contributor", false},
		{"editor", "editor", false},
		{"administrator", "administrator", false},
	}
	actions := []struct {
		name string
		want []int // per actor, in the order above
		do   func(t *testing.T, h entryHarness, id uuid.UUID, token string) int
	}{
		{"edit", []int{ok, denied, denied, ok, ok}, func(t *testing.T, h entryHarness, id uuid.UUID, token string) int {
			status, _ := putEntry(t, h.app, h.pool, id, token,
				map[string]any{"type": "page", "slug": h.slug, "lang": "en", "title": "Edited"})
			return status
		}},
		{"publish", []int{ok, denied, denied, ok, ok}, func(t *testing.T, h entryHarness, id uuid.UUID, token string) int {
			status, _ := apiRequest(t, h.app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/status", token,
				map[string]any{"status": "published"})
			return status
		}},
		{"status change", []int{ok, denied, denied, ok, ok}, func(t *testing.T, h entryHarness, id uuid.UUID, token string) int {
			status, _ := apiRequest(t, h.app, http.MethodPost, "/api/v1/admin/entries/"+id.String()+"/status", token,
				map[string]any{"status": "private"})
			return status
		}},
		{"delete", []int{noContent, denied, denied, noContent, noContent}, func(t *testing.T, h entryHarness, id uuid.UUID, token string) int {
			status, _ := apiRequest(t, h.app, http.MethodDelete, "/api/v1/admin/entries/"+id.String(), token, nil)
			return status
		}},
	}

	app, pool := testApp(t)
	for _, action := range actions {
		for i, actor := range actors {
			t.Run(action.name+"/"+actor.name, func(t *testing.T) {
				owner := tokenFor(t, pool, "author")
				slug := "owned-" + uuid.NewString()[:8]
				status, raw := apiRequest(t, app, http.MethodPost, "/api/v1/admin/entries", owner,
					map[string]any{"type": "page", "slug": slug, "lang": "en", "title": "Owned"})
				if status != http.StatusCreated {
					t.Fatalf("create: %d %s", status, raw)
				}
				id := decodeData[content.Entry](t, raw).ID
				token := owner
				if !actor.own {
					token = tokenFor(t, pool, actor.role)
				}
				got := action.do(t, entryHarness{app: app, pool: pool, slug: slug}, id, token)
				if got != action.want[i] {
					t.Fatalf("%s by %s = %d, want %d", action.name, actor.name, got, action.want[i])
				}
			})
		}
	}
}

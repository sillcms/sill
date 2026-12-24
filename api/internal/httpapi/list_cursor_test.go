package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

type cursorPage struct {
	Data []struct {
		ID uuid.UUID `json:"id"`
	} `json:"data"`
	Total      int    `json:"total"`
	NextCursor string `json:"next_cursor"`
	Remaining  int    `json:"remaining"`
}

// readByCursor reads path page after page, two items each, and calls between
// after every page.
func readByCursor(t *testing.T, app *fiber.App, path, token string, between func()) (ids []uuid.UUID, remaining []int) {
	t.Helper()
	next := ""
	for {
		status, raw := request(t, app, http.MethodGet, path+"&limit=2&cursor="+url.QueryEscape(next), token, "")
		var p cursorPage
		if err := json.Unmarshal(raw, &p); err != nil || status != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, status, raw)
		}
		for _, item := range p.Data {
			ids = append(ids, item.ID)
		}
		remaining = append(remaining, p.Remaining)
		if p.NextCursor == "" || len(remaining) > 10 {
			return ids, remaining
		}
		next = p.NextCursor
		between()
	}
}

func TestListsPageByCursor(t *testing.T) {
	app, pool, _ := mediaApp(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.UTC)
	editor, author := roleToken(t, pool, "editor"), testdb.User(t, pool, "author")
	insertEntry := func(created time.Time, by uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, title, author_id, created_at)
			VALUES ($1::uuid, 'post', $1::uuid::text, 'en', $1::uuid, 'Cursor', $2, $3)`, id, by, created); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertFile := func(created time.Time, _ uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status, created_at)
			VALUES ($1::uuid, $1::uuid::text, 'cursor.png', 'image/png', 1, '', 'live', $2)`, id, created); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, list := range []struct {
		name, path string
		insert     func(time.Time, uuid.UUID) uuid.UUID
		remove     string
	}{
		{"entries", "/api/v1/admin/entries?q=Cursor&sort=-created_at", insertEntry, `DELETE FROM entries WHERE id = $1`},
		{"media", "/api/v1/admin/media?q=cursor", insertFile, `DELETE FROM media WHERE id = $1`},
	} {
		t.Run(list.name, func(t *testing.T) {
			// The last four share one time, so the page breaks fall between equal times too.
			var want []uuid.UUID
			for i := range 7 {
				want = append(want, list.insert(at.Add(-time.Duration(min(i, 3))*time.Microsecond), author))
			}
			gone := want[0]
			changed := false
			got, remaining := readByCursor(t, app, list.path, editor, func() {
				if changed {
					return
				}
				changed = true
				// Somebody deletes an item already read and adds another one.
				if _, err := pool.Exec(ctx, list.remove, gone); err != nil {
					t.Fatal(err)
				}
				list.insert(at.Add(time.Hour), author)
			})
			sorted := func(ids []uuid.UUID) []string {
				var out []string
				for _, id := range ids {
					out = append(out, id.String())
				}
				slices.Sort(out)
				return out
			}
			if !slices.Equal(sorted(got), sorted(want)) {
				t.Errorf("read %v, want each of %v once", got, want)
			}
			if want := []int{5, 3, 1, 0}; !slices.Equal(remaining, want) {
				t.Errorf("remaining = %v, want %v", remaining, want)
			}

			_, raw := request(t, app, http.MethodGet, list.path+"&limit=1", editor, "")
			var first cursorPage
			if err := json.Unmarshal(raw, &first); err != nil || first.NextCursor == "" {
				t.Fatalf("first page = %s", raw)
			}
			other := strings.Replace(list.path, "&sort=-created_at", "", 1)
			for name, query := range map[string]string{
				"another order": other + "&sort=" + map[string]string{"entries": "title", "media": "name"}[list.name] + "&cursor=" + first.NextCursor,
				"an offset":     list.path + "&offset=1&cursor=" + first.NextCursor,
				"other text":    list.path + "&cursor=2",
			} {
				if status, raw := request(t, app, http.MethodGet, query, editor, ""); status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"cursor"`) {
					t.Errorf("a cursor with %s = %d %s, want 422 on cursor", name, status, raw)
				}
			}
		})
	}

	t.Run("an author reads and counts only their own entries", func(t *testing.T) {
		writer := testdb.User(t, pool, "author")
		var want []uuid.UUID
		for i := range 3 {
			want = append(want, insertEntry(at.Add(-time.Duration(i)*time.Hour), writer))
		}
		token, _, err := auth.NewStore(pool).CreateToken(ctx, writer, "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		got, remaining := readByCursor(t, app, "/api/v1/admin/entries?sort=-created_at", token, func() {})
		if !slices.Equal(got, want) || !slices.Equal(remaining, []int{1, 0}) {
			t.Errorf("read %v with remaining %v, want %v with [1 0]", got, remaining, want)
		}
	})
}

func TestLinkedEntriesInOneRequest(t *testing.T) {
	app, pool := newApp(t)
	mine, writer := testdb.User(t, pool, "author"), testdb.User(t, pool, "author")
	ada, grace := linkedEntry(t, pool, "Ada", "published", mine), linkedEntry(t, pool, "Grace", "trash", writer)
	missing := uuid.New()
	path := fmt.Sprintf("/api/v1/admin/entries/links?ids=%s,%s,%s", ada, grace, missing)
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), mine, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token string
		want        map[uuid.UUID]content.LinkedEntry
	}{
		{"an administrator", adminToken, map[uuid.UUID]content.LinkedEntry{
			ada: {Title: "Ada", Status: "published", Lang: "en"}, grace: {Title: "Grace", Status: "trash", Lang: "en"},
		}},
		{"an author", token, map[uuid.UUID]content.LinkedEntry{
			ada: {Title: "Ada", Status: "published", Lang: "en"}, grace: {Restricted: true},
		}},
	} {
		status, raw := request(t, app, http.MethodGet, path, tc.token, "")
		if status != http.StatusOK {
			t.Fatalf("%s: links = %d %s", tc.name, status, raw)
		}
		got := tokenData[map[uuid.UUID]content.LinkedEntry](t, raw)
		if len(got) != len(tc.want) || got[ada] != tc.want[ada] || got[grace] != tc.want[grace] {
			t.Errorf("%s gets %+v, want %+v", tc.name, got, tc.want)
		}
	}

	if status, _ := request(t, app, http.MethodGet, path, "", ""); status != http.StatusUnauthorized {
		t.Errorf("links without a session = %d, want 401", status)
	}
	scoped := issue(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), auth.NewToken{Name: "writer", Scopes: []string{string(auth.CapEntriesEditAny)}})
	if status, raw := request(t, app, http.MethodGet, path, scoped, ""); status != http.StatusForbidden || strings.Contains(string(raw), "Ada") {
		t.Errorf("links for a token without entries:read = %d %s, want 403", status, raw)
	}
	reader := issue(t, auth.NewStore(pool), testdb.User(t, pool, "editor"), auth.NewToken{Name: "reader", Scopes: []string{string(auth.CapEntriesRead)}})
	status, raw := request(t, app, http.MethodGet, path, reader, "")
	if status != http.StatusOK {
		t.Fatalf("links for a read-only token = %d %s, want 200", status, raw)
	}
	got := tokenData[map[uuid.UUID]content.LinkedEntry](t, raw)
	if len(got) != 2 || got[ada] != (content.LinkedEntry{Restricted: true}) || got[grace] != (content.LinkedEntry{Restricted: true}) {
		t.Errorf("a read-only token gets %+v, want Ada and Grace restricted", got)
	}
	fifty := strings.TrimSuffix(strings.Repeat(ada.String()+",", 50), ",")
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/entries/links?ids="+fifty, adminToken, ""); status != http.StatusOK {
		t.Errorf("50 ids = %d %s, want 200", status, raw)
	}
	for name, ids := range map[string]string{"none": "", "no id": "x", "an empty one": ada.String() + ",", "51": fifty + "," + ada.String()} {
		if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/entries/links?ids="+ids, adminToken, ""); status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"ids"`) {
			t.Errorf("%s = %d %s, want 422 on ids", name, status, raw)
		}
	}
}

func linkedEntry(t *testing.T, pool *pgxpool.Pool, title, status string, by uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, author_id)
		VALUES ($1::uuid, 'post', $1::uuid::text, 'en', $1::uuid, $2, $3, $4)`, id, status, title, by); err != nil {
		t.Fatal(err)
	}
	return id
}

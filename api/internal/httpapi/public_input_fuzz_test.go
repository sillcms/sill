package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"gocms/api/internal/publicapi"
)

func FuzzPublicInputParsing(f *testing.F) {
	validEntryCursor := base64.RawURLEncoding.EncodeToString([]byte("2026-01-02T03:04:05Z|550e8400-e29b-41d4-a716-446655440000"))
	validTermCursor := base64.RawURLEncoding.EncodeToString([]byte(`{"Taxonomy":"category","Name":"News","ID":"550e8400-e29b-41d4-a716-446655440000"}`))
	for _, seed := range [][4]string{
		{"", "", "", ""},
		{validEntryCursor, validTermCursor, "10", "20"},
		{"not-base64!on-a-cursor", "e30", "0", "-1"},
		{"////", "AAAA", "101", "999999999999999999999"},
	} {
		f.Add(seed[0], seed[1], seed[2], seed[3])
	}
	app := fiber.New()
	f.Fuzz(func(t *testing.T, entryCursor, termCursor, limitRaw, offsetRaw string) {
		cursor, err := publicAPICursor(entryCursor)
		if err == nil {
			if entryCursor != "" && cursor == nil {
				t.Fatal("non-empty entry cursor parsed to nil without error")
			}
			if cursor != nil {
				canonical := cursor.PublishedAt.UTC().Format(time.RFC3339Nano) + "|" + cursor.ID.String()
				again, againErr := publicAPICursor(base64.RawURLEncoding.EncodeToString([]byte(canonical)))
				if againErr != nil || again == nil || !again.PublishedAt.Equal(cursor.PublishedAt) || again.ID != cursor.ID {
					t.Fatalf("entry cursor does not round-trip: first %+v, second %+v, second err %v", cursor, again, againErr)
				}
			}
		}

		term, err := publicTermCursor(termCursor)
		if err == nil {
			if termCursor != "" && term == nil {
				t.Fatal("non-empty term cursor parsed to nil without error")
			}
			if term != nil {
				raw, err := json.Marshal(term)
				if err != nil {
					t.Fatalf("accepted term cursor does not marshal: %v", err)
				}
				again, err := publicTermCursor(base64.RawURLEncoding.EncodeToString(raw))
				if err != nil || again == nil || *again != *term {
					t.Fatalf("term cursor does not round-trip: first %+v, second %+v, err %v", term, again, err)
				}
			}
		}

		raw := &fasthttp.RequestCtx{}
		raw.Request.SetRequestURI("/?limit=" + url.QueryEscape(limitRaw) + "&offset=" + url.QueryEscape(offsetRaw))
		c := app.AcquireCtx(raw)
		limit, offset, pageErr := listPage(c)
		searchLimit, searchOK := publicapi.SearchRoute.Limit(c.Query("limit"))
		app.ReleaseCtx(c)
		if pageErr == nil {
			if limit < 1 || limit > maxListLimit {
				t.Fatalf("listPage limit = %d for %q, want 1..%d", limit, limitRaw, maxListLimit)
			}
			if offset < 0 {
				t.Fatalf("listPage offset = %d for %q, want non-negative", offset, offsetRaw)
			}
		}
		if searchOK && (searchLimit < 1 || searchLimit > 50) {
			t.Fatalf("search limit = %d for %q, want 1..50", searchLimit, limitRaw)
		}
	})
}

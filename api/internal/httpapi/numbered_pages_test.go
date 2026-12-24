package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/settings"
	"gocms/api/internal/testdb"
)

type numberedPage struct {
	IDs    []string
	Next   string
	Counts map[string]int64
	// Total is the list's own count: counts of its language, or the term's.
	Total int64
}

func getNumberedPage(t *testing.T, app *fiber.App, path, lang string) (numberedPage, http.Header) {
	t.Helper()
	status, raw, header := apiRequestHeader(t, app, http.MethodGet, path, "", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, status, raw)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Next   string           `json:"next_cursor"`
		Counts map[string]int64 `json:"counts"`
		Term   *struct {
			Count int64 `json:"count"`
		} `json:"term"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	page := numberedPage{IDs: []string{}, Next: body.Next, Counts: body.Counts, Total: body.Counts[lang]}
	for _, entry := range body.Data {
		page.IDs = append(page.IDs, entry.ID)
	}
	if body.Term != nil {
		page.Total = body.Term.Count
	}
	return page, header
}

// numberedPageLists fills an empty database and returns the path of each kind
// of list with the language it is in. Entries share publish times four by four,
// and the other language has two of the default language's twelve posts itself.
func numberedPageLists(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	testdb.Reset(t, pool)
	var def string
	if err := pool.QueryRow(t.Context(), `SELECT code FROM languages WHERE is_default`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	other := publicAPILanguage(t, pool)
	termID := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group) VALUES ($1, 'tag', $2, 'numbered', 'Numbered', $1)`, termID, def); err != nil {
		t.Fatal(err)
	}
	at := func(i int) time.Time {
		return time.Date(2026, 3, 1, 0, 0, 0, 123456000, time.UTC).Add(time.Duration(-i/4) * time.Hour)
	}
	for i := range 12 {
		group := uuid.New()
		id := insertFallbackEntry(t, pool, "post", def, fmt.Sprintf("numbered-%d", i), group, at(i))
		if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, id, termID); err != nil {
			t.Fatal(err)
		}
		if i == 1 || i == 6 || i == 9 {
			translation := insertFallbackEntry(t, pool, "post", other, fmt.Sprintf("translated-%d", i), group, at(i))
			if i == 9 {
				if _, err := pool.Exec(t.Context(), `UPDATE entries SET status = 'draft' WHERE id = $1`, translation); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for i := range 3 {
		insertFallbackEntry(t, pool, "post", other, fmt.Sprintf("own-%d", i), uuid.New(), at(2*i))
		insertFallbackEntry(t, pool, "page", def, fmt.Sprintf("page-%d", i), uuid.New(), at(2*i))
	}
	return map[string]string{
		"/api/public/v1/entries?type=post&lang=" + def:            def,
		"/api/public/v1/entries?type=post&lang=" + other:          other,
		"/api/public/v1/entries?lang=" + other:                    other,
		"/api/public/v1/terms/tag/" + def + "/numbered/entries?x": def,
	}
}

func TestNumberedPagesHoldWhatTheCursorReads(t *testing.T) {
	_, pool := testApp(t)
	lists := numberedPageLists(t, pool)
	for rule, app := range map[string]*fiber.App{
		"hide":    fallbackApp(pool, settings.LanguageFallback{Post: settings.FallbackHide, Page: settings.FallbackHide}),
		"default": fallbackApp(pool, settings.LanguageFallback{Post: settings.FallbackDefault, Page: settings.FallbackHide}),
	} {
		for path, lang := range lists {
			t.Run(rule+" "+strings.Replace(path, lang, "lang", 1), func(t *testing.T) {
				path += "&limit=3"
				var walked []numberedPage
				read, cursor := int64(0), ""
				for {
					page, _ := getNumberedPage(t, app, path+cursor, lang)
					walked = append(walked, page)
					read += int64(len(page.IDs))
					if page.Next == "" {
						break
					}
					cursor = "&cursor=" + page.Next
				}
				if len(walked) < 2 || read != walked[0].Total {
					t.Fatalf("read %d entries in %d pages, counted %d", read, len(walked), walked[0].Total)
				}
				for i, want := range walked {
					got, header := getNumberedPage(t, app, fmt.Sprintf("%s&page=%d", path, i+1), lang)
					if !reflect.DeepEqual(got, want) {
						t.Errorf("page %d = %+v, want %+v as by cursor", i+1, got, want)
					}
					if strings.Contains(header.Get(fiber.HeaderCacheControl), "no-store") {
						t.Errorf("page %d is not storable", i+1)
					}
				}
				for _, page := range []string{fmt.Sprint(len(walked) + 1), "33333"} {
					got, header := getNumberedPage(t, app, path+"&page="+page, lang)
					if len(got.IDs) != 0 || got.Next != "" || got.Total != walked[0].Total {
						t.Errorf("page %s past the end = %+v, want no entries and the list's count", page, got)
					}
					if header.Get(fiber.HeaderCacheControl) != "no-store" {
						t.Errorf("page %s past the end: Cache-Control %q, want no-store", page, header.Get(fiber.HeaderCacheControl))
					}
				}
			})
		}
	}
}

// listQueryCounter counts all queries and, apart from them, those that read a
// page of a list.
type listQueryCounter struct {
	queryCounter
	lists atomic.Int64
}

func (q *listQueryCounter) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q.countList(data.SQL)
	return q.queryCounter.TraceQueryStart(ctx, conn, data)
}

func (q *listQueryCounter) TraceBatchStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchStartData) context.Context {
	for _, query := range data.Batch.QueuedQueries {
		q.countList(query.SQL)
	}
	return q.queryCounter.TraceBatchStart(ctx, conn, data)
}

func (q *listQueryCounter) countList(sql string) {
	if strings.Contains(sql, "OFFSET") {
		q.lists.Add(1)
	}
}

func TestNumberedPageQueries(t *testing.T) {
	_, pool := testApp(t)
	lists := numberedPageLists(t, pool)
	cfg, err := pgxpool.ParseConfig(pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	counter := &listQueryCounter{}
	cfg.ConnConfig.Tracer = counter
	traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(traced.Close)
	app := fallbackApp(traced, settings.LanguageFallback{Post: settings.FallbackDefault})
	for path, lang := range lists {
		read := func(query string) (page numberedPage, all, lists int64) {
			counter.n.Store(0)
			counter.lists.Store(0)
			page, _ = getNumberedPage(t, app, path+"&limit=3"+query, lang)
			return page, counter.n.Load(), counter.lists.Load()
		}
		_, first, _ := read("")
		if _, all, lists := read("&page=2"); all != first || lists != 1 {
			t.Errorf("%s page 2: %d queries, %d of the list; want %d as for the first page, 1 of the list", path, all, lists, first)
		}
		if _, _, lists := read("&page=33333"); lists != 0 {
			t.Errorf("%s past the end read the list %d times, want 0", path, lists)
		}
		if strings.Contains(path, "/terms/") {
			continue
		}
		page, all, _ := read("&counts=false")
		if all != first-1 || len(page.IDs) != 3 || page.Counts == nil || len(page.Counts) != 0 {
			t.Errorf("%s counts=false: %d queries and %+v; want %d queries, 3 entries and empty counts", path, all, page, first-1)
		}
	}
}

func TestNumberedPageRefusals(t *testing.T) {
	_, pool := testApp(t)
	lists := numberedPageLists(t, pool)
	app := fallbackApp(pool, settings.LanguageFallback{})
	for path, lang := range lists {
		page, _ := getNumberedPage(t, app, path+"&limit=3", lang)
		queries := []string{"&page=0", "&page=-1", "&page=two", "&page=99999999999999999999", "&page=1001&limit=100", "&page=2001", "&page=2&cursor=" + page.Next}
		if !strings.Contains(path, "/terms/") {
			queries = append(queries, "&counts=no", "&resolve_media=no")
		}
		for _, query := range queries {
			if status, raw := apiRequest(t, app, http.MethodGet, path+query, "", nil); status != http.StatusUnprocessableEntity {
				t.Errorf("GET %s%s = %d %s, want 422", path, query, status, raw)
			}
		}
		if status, raw := apiRequest(t, app, http.MethodGet, path+"&page=1000&limit=100", "", nil); status != http.StatusOK {
			t.Errorf("the furthest numbered page of %s = %d %s, want 200", path, status, raw)
		}
	}
}

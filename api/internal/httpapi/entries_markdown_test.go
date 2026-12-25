package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
)

// importRequest uploads file as post.md. The caller adds credentials.
func importRequest(t *testing.T, field, file string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile(field, "post.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, file)
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/entries/import", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func sendRequest(t *testing.T, app *fiber.App, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	// A zip near the size limit takes over a second on a busy machine.
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, raw
}

func importMarkdown(t *testing.T, app *fiber.App, token, file string) (int, []byte) {
	t.Helper()
	req := importRequest(t, "file", file)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, raw := sendRequest(t, app, req)
	return resp.StatusCode, raw
}

func fetchFile(t *testing.T, app *fiber.App, method, path, token, body string) (*http.Response, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	return sendRequest(t, app, req)
}

func TestEntryMarkdownExportAndImport(t *testing.T) {
	app, pool := newApp(t)
	author, contributor := opsUser(t, pool, "author"), opsUser(t, pool, "contributor")
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, width, height)
		VALUES ($1, 'cat.png', 'cat.png', 'image/png', 1, '', 30, 20)`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	id := opsEntry(t, app, author, "a-post", map[string]any{"title": "A post", "body": json.RawMessage(`[
		{"_type":"block","style":"h2","children":[{"_type":"span","text":"Heading"}]},
		{"_type":"block","listItem":"bullet","level":1,"markDefs":[{"_type":"link","_key":"l","href":"/about/"}],"children":[{"_type":"span","text":"a link","marks":["l"]}]},
		{"_type":"image","src":"/media/cat.png","alt":"A cat","width":30,"height":20},
		{"_type":"code","language":"sh","code":"ls"},
		{"_type":"video","_key":"v","url":"https://v.example/1","title":"--> \u003cscript>"}
	]`)})
	path := "/api/v1/admin/entries/" + id.String() + "/export"

	resp, file := fetchFile(t, app, http.MethodGet, path, author.token, "")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/markdown") ||
		resp.Header.Get("Content-Disposition") != `attachment; filename="a-post.md"` || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("export = %d %v %s", resp.StatusCode, resp.Header, file)
	}
	for _, want := range []string{"---\ntitle: A post\nslug: a-post\nlang: en\ntype: post\n---\n", "\n## Heading\n", "\n- [a link](/about/)\n", "\n![A cat](/media/cat.png)\n", "\n```sh\nls\n```\n", "\n<!-- sill:block {"} {
		if !strings.Contains(string(file), want) {
			t.Errorf("no %q in\n%s", want, file)
		}
	}

	for _, slug := range []string{"a-post-copy", "a-post-copy-2"} {
		status, raw := importMarkdown(t, app, contributor.token, string(file))
		var got struct {
			Data  content.Entry
			Notes []string
		}
		if err := json.Unmarshal(raw, &got); err != nil || status != http.StatusCreated {
			t.Fatalf("import = %d %s", status, raw)
		}
		if got.Data.Slug != slug || got.Data.Status != "draft" || got.Data.AuthorID == nil || *got.Data.AuthorID != contributor.id || got.Notes == nil || len(got.Notes) != 0 {
			t.Errorf("imported %s, want the caller's draft %s without notes", raw, slug)
		}
		var blocks []map[string]any
		if err := json.Unmarshal(got.Data.Body, &blocks); err != nil {
			t.Fatal(err)
		}
		types := []string{}
		for _, b := range blocks {
			types = append(types, b["_type"].(string))
		}
		if !slices.Equal(types, []string{"block", "block", "image", "code", "video"}) || blocks[4]["_key"] != "v" || blocks[4]["title"] != "--> <script>" || blocks[2]["width"] != 30.0 {
			t.Errorf("blocks = %s", got.Data.Body)
		}
	}

	for name, tt := range map[string]struct {
		file, want string
		status     int
	}{
		"2 MB":       {"---\ntitle: a\n---\n" + strings.Repeat("a", 2<<20), "file is too large", http.StatusRequestEntityTooLarge},
		"just over":  {"---\ntitle: a\n---\n" + strings.Repeat("a", 1<<20), "file is too large", http.StatusRequestEntityTooLarge},
		"no title":   {"---\nslug: a\n---\n", `"field":"title"`, http.StatusUnprocessableEntity},
		"bad block":  {"---\ntitle: a\n---\n<!-- sill:block {\"_type\":\"image\",\"src\":\"https://x.example/a.png\"} -->\n", `"path":"body[0].src"`, http.StatusUnprocessableEntity},
		"NUL inside": {"---\ntitle: a\n---\n<!-- sill:block {\"_type\":\"code\",\"code\":\"\\u0000\"} -->\n", "NUL", http.StatusUnprocessableEntity},
	} {
		if status, raw := importMarkdown(t, app, author.token, tt.file); status != tt.status || !strings.Contains(string(raw), tt.want) {
			t.Errorf("%s = %d %.300s, want %d with %s", name, status, raw, tt.status, tt.want)
		}
	}
	req := importRequest(t, "other", "x")
	req.Header.Set("Authorization", "Bearer "+author.token)
	if resp, raw := sendRequest(t, app, req); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("without a file = %d %s, want 400", resp.StatusCode, raw)
	}
}

func TestEntryMarkdownAccess(t *testing.T) {
	app, pool := newApp(t)
	author, contributor, editor := opsUser(t, pool, "author"), opsUser(t, pool, "contributor"), opsUser(t, pool, "editor")
	theirs := opsEntry(t, app, author, "theirs", nil)
	own := opsEntry(t, app, contributor, "own", nil)
	tokens := auth.NewStore(pool)
	creates := issue(t, tokens, author.id, auth.NewToken{Name: "creates", Scopes: []string{string(auth.CapEntriesCreate)}})
	reads := issue(t, tokens, author.id, auth.NewToken{Name: "reads", Scopes: []string{string(auth.CapEntriesRead)}})
	readOnly := issue(t, tokens, editor.id, auth.NewToken{Name: "reader", Access: auth.AccessRead})

	export := "/api/v1/admin/entries/" + theirs.String() + "/export"
	ids := `{"ids":["` + theirs.String() + `","` + own.String() + `"]}`
	for _, tt := range []struct {
		name, method, path, token, body string
		want                            int
	}{
		{"an author's entry for a contributor", http.MethodGet, export, contributor.token, "", http.StatusForbidden},
		{"their own for a token that only creates", http.MethodGet, export, creates, "", http.StatusForbidden},
		{"their own for a token that only reads", http.MethodGet, export, reads, "", http.StatusOK},
		{"for a read-only token", http.MethodGet, export, readOnly, "", http.StatusOK},
		{"an unknown entry", http.MethodGet, "/api/v1/admin/entries/" + uuid.NewString() + "/export", editor.token, "", http.StatusNotFound},
		{"several for a token that only creates", http.MethodPost, "/api/v1/admin/entries/export", creates, ids, http.StatusForbidden},
		{"no ids", http.MethodPost, "/api/v1/admin/entries/export", editor.token, `{"ids":[]}`, http.StatusUnprocessableEntity},
	} {
		if resp, raw := fetchFile(t, app, tt.method, tt.path, tt.token, tt.body); resp.StatusCode != tt.want {
			t.Errorf("%s = %d %s, want %d", tt.name, resp.StatusCode, raw, tt.want)
		}
	}
	const file = "---\ntitle: Imported\n---\n"
	for name, token := range map[string]string{"only reads": reads, "is read-only": readOnly} {
		if status, raw := importMarkdown(t, app, token, file); status != http.StatusForbidden {
			t.Errorf("import with a token that %s = %d %s, want 403", name, status, raw)
		}
	}
	if status, raw := importMarkdown(t, app, creates, file); status != http.StatusCreated {
		t.Errorf("import with a token that creates = %d %s, want 201", status, raw)
	}

	zipped := func(token string) (names []string, skipped, list string) {
		t.Helper()
		resp, raw := fetchFile(t, app, http.MethodPost, "/api/v1/admin/entries/export", token, ids)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/zip" {
			t.Fatalf("export = %d %s", resp.StatusCode, raw)
		}
		r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range r.File {
			names = append(names, f.Name)
			if f.Name == "skipped.txt" {
				in, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				text, err := io.ReadAll(in)
				if err != nil {
					t.Fatal(err)
				}
				list = string(text)
			}
		}
		return names, resp.Header.Get("X-Skipped-Count"), list
	}
	if names, skipped, _ := zipped(editor.token); !slices.Equal(names, []string{"theirs.md", "own.md"}) || skipped != "" {
		t.Errorf("an editor got %v, skipped %q", names, skipped)
	}
	if names, skipped, list := zipped(contributor.token); !slices.Equal(names, []string{"own.md", "skipped.txt"}) || skipped != "1" || !strings.Contains(list, theirs.String()) || strings.Contains(list, own.String()) {
		t.Errorf("a contributor got %v, skipped %s: %q", names, skipped, list)
	}
}

func TestMarkdownImportCountsAsASave(t *testing.T) {
	app, _ := newApp(t, func(d *httpapi.Deps) { d.EntrySaveRate = 1 })
	if status, raw := importMarkdown(t, app, adminToken, "x"); status != http.StatusUnprocessableEntity {
		t.Fatalf("first import = %d %s, want 422", status, raw)
	}
	if status, raw := importMarkdown(t, app, adminToken, "x"); status != http.StatusTooManyRequests {
		t.Errorf("second import = %d %s, want 429", status, raw)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, `{}`); status != http.StatusTooManyRequests {
		t.Errorf("save after it = %d %s, want 429", status, raw)
	}
}

func TestMarkdownExportsAreLimitedPerUser(t *testing.T) {
	app, pool := newApp(t)
	author, other := opsUser(t, pool, "author"), opsUser(t, pool, "author")
	rows, err := pool.Query(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, body, author_id)
		SELECT gen_random_uuid(), 'post', 'entry-' || n, 'en', gen_random_uuid(), 'Entry ' || n, jsonb_build_array(jsonb_build_object('_type', 'block', 'children',
			jsonb_build_array(jsonb_build_object('_type', 'span', 'text', repeat('A sentence with ten words in it, or about that. ', 120))))), $1
		FROM generate_series(1, 100) n RETURNING id::text`, author.id)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	hundred, err := json.Marshal(map[string]any{"ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, method, path, body string
		limit                    int
	}{
		{"downloads", http.MethodGet, "/api/v1/admin/entries/" + ids[0] + "/export", "", 60},
		{"zips of 100 entries", http.MethodPost, "/api/v1/admin/entries/export", string(hundred), 6},
	} {
		for i := range tt.limit {
			resp, raw := fetchFile(t, app, tt.method, tt.path, author.token, tt.body)
			if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Skipped-Count") != "" {
				t.Fatalf("%s: %d of %d = %d %.200s, want 200 with every entry", tt.name, i+1, tt.limit, resp.StatusCode, raw)
			}
		}
		if resp, _ := fetchFile(t, app, tt.method, tt.path, author.token, tt.body); resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
			t.Errorf("%s: one more = %d, want 429 with Retry-After", tt.name, resp.StatusCode)
		}
		if resp, _ := fetchFile(t, app, tt.method, tt.path, other.token, tt.body); resp.StatusCode == http.StatusTooManyRequests {
			t.Errorf("%s: another user shares the count", tt.name)
		}
	}
}

func TestMarkdownWorkIsOneAtATimePerUser(t *testing.T) {
	app, pool := newApp(t)
	author, other := opsUser(t, pool, "author"), opsUser(t, pool, "author")
	id := opsEntry(t, app, author, "one", nil)
	body := fmt.Sprintf(`{"ids":["%s"]}`, id)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	export := func(ctx context.Context, token string) (int, string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+ln.Addr().String()+"/api/v1/admin/entries/export", strings.NewReader(body))
		if err != nil {
			return 0, "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), err
	}

	// A lock on the entries keeps an export under way for as long as the test
	// needs, at most 10 seconds.
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() { _ = tx.Rollback(context.Background()) })
	defer release()
	defer time.AfterFunc(10*time.Second, release).Stop()
	if _, err := tx.Exec(t.Context(), `LOCK TABLE entries IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	waiting := func(n int) {
		t.Helper()
		for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
			var got int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got == n {
				return
			}
			if time.Since(start) > 5*time.Second {
				t.Fatalf("%d exports wait for the lock, want %d", got, n)
			}
		}
	}

	// An import of the same user has a place of its own, so it starts.
	upload := func(token string) (int, string, error) {
		req := importRequest(t, "file", "---\ntitle: a\n---\nb\n")
		req.URL.Scheme, req.URL.Host, req.RequestURI = "http", ln.Addr().String(), ""
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), err
	}

	// The first download is cancelled while its zip is being built.
	ctx, cancel := context.WithCancel(t.Context())
	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)
		_, _, _ = export(ctx, author.token)
	}()
	waiting(1)

	status, raw, err := export(t.Context(), author.token)
	if err != nil || status != http.StatusConflict || !strings.Contains(raw, "another export of yours is still running") {
		t.Errorf("a second export = %d %.200s %v, want 409", status, raw, err)
	}

	single, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/api/v1/admin/entries/"+id.String()+"/export", nil)
	if err != nil {
		t.Fatal(err)
	}
	single.Header.Set("Authorization", "Bearer "+author.token)
	resp, err := http.DefaultClient.Do(single)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("a download of one entry while a zip is built = %d, want 409", resp.StatusCode)
	}

	imported := make(chan int, 1)
	go func() {
		status, _, _ := upload(author.token)
		imported <- status
	}()
	waiting(2) // the import waits for the same lock
	status, raw, err = upload(author.token)
	if err != nil || status != http.StatusConflict || !strings.Contains(raw, "another import of yours is still running") {
		t.Errorf("a second import = %d %.200s %v, want 409", status, raw, err)
	}

	others := make(chan int, 1)
	go func() {
		status, _, _ := export(t.Context(), other.token)
		others <- status
	}()
	waiting(3) // another user's export starts

	cancel()
	<-cancelled
	release()
	if status := <-others; status != http.StatusOK {
		t.Errorf("another user = %d, want 200", status)
	}
	if status := <-imported; status != http.StatusCreated {
		t.Errorf("the first import = %d, want 201", status)
	}
	// The next file of the same user imports once the first is done.
	if status, raw, err := upload(author.token); err != nil || status != http.StatusCreated {
		t.Errorf("the next import = %d %.200s %v, want 201", status, raw, err)
	}
	// The cancelled export frees its place when its work ends.
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		status, raw, err := export(t.Context(), author.token)
		if err == nil && status == http.StatusOK {
			break
		}
		if status != http.StatusConflict || time.Since(start) > 3*time.Second {
			t.Fatalf("after the cancelled export = %d %.200s %v, want 200", status, raw, err)
		}
	}
}

// Text that repeats takes next to nothing in the zip, and a block's key is not
// in the file at all, so only the size of the entries can refuse these.
func TestMarkdownZipLimitsTheSizeOfItsEntries(t *testing.T) {
	const each = 1 << 20
	for _, large := range []string{"code", "_key"} {
		t.Run(large, func(t *testing.T) {
			app, pool := newApp(t)
			author := opsUser(t, pool, "author")
			rows, err := pool.Query(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, body, author_id)
				SELECT gen_random_uuid(), 'post', 'entry-' || n, 'en', gen_random_uuid(), 'Entry ' || n,
					jsonb_build_array('{"_type":"code","_key":"a","code":"a"}'::jsonb || jsonb_build_object($2::text, repeat('a', $3))), $1
				FROM generate_series(1, $4) n RETURNING id::text`, author.id, large, each, content.MaxMarkdownZip/each)
			if err != nil {
				t.Fatal(err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			export := func(ids []string) (int, string) {
				body, err := json.Marshal(map[string]any{"ids": ids})
				if err != nil {
					t.Fatal(err)
				}
				resp, raw := fetchFile(t, app, http.MethodPost, "/api/v1/admin/entries/export", author.token, string(body))
				return resp.StatusCode, string(raw)
			}
			if status, raw := export(ids[1:]); status != http.StatusOK || len(raw) > each {
				t.Errorf("one entry less than the limit = %d with %d bytes, want a small zip", status, len(raw))
			}
			// Each entry is a little larger than its one long text, so together
			// these are just over the limit.
			if status, raw := export(ids); status != http.StatusRequestEntityTooLarge || !strings.Contains(raw, "larger than 32 MB together: select fewer entries") {
				t.Errorf("over the limit = %d %.300q, want 413 with the limit", status, raw)
			}
		})
	}
}

func TestMarkdownWhileViewingAsAnotherUser(t *testing.T) {
	app, pool := newApp(t)
	personWithPassword(t, pool, "admin@example.test")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'administrator' WHERE email = 'admin@example.test'`); err != nil {
		t.Fatal(err)
	}
	other, target := opsUser(t, pool, "author"), opsUser(t, pool, "contributor")
	theirs := opsEntry(t, app, other, "not-the-targets", nil)
	cookie := sessionCookie(t, login(t, app, "admin@example.test", sessionPassword)).Value
	export := "/api/v1/admin/entries/" + theirs.String() + "/export"
	if r := cookieRequest(t, app, http.MethodGet, export, cookie, false, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("export as the administrator = %d, want 200", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodPost, "/api/v1/admin/users/"+target.id.String()+"/impersonate", cookie, true, `{"reason":"test"}`); r.StatusCode != http.StatusCreated {
		t.Fatalf("start = %d", r.StatusCode)
	}
	if r := cookieRequest(t, app, http.MethodGet, export, cookie, false, ""); r.StatusCode != http.StatusForbidden {
		t.Errorf("export while viewing as a contributor = %d, want 403", r.StatusCode)
	}
	req := importRequest(t, "file", "---\ntitle: Seen as\n---\n")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	req.Header.Set(auth.CSRFHeader, "1")
	resp, raw := sendRequest(t, app, req)
	var got struct{ Data content.Entry }
	if err := json.Unmarshal(raw, &got); err != nil || resp.StatusCode != http.StatusCreated || got.Data.AuthorID == nil || *got.Data.AuthorID != target.id {
		t.Errorf("import while viewing as = %d %s, want a draft of the target", resp.StatusCode, raw)
	}
}

func TestImportedMarkdownIsSafeOnTheSite(t *testing.T) {
	app, _ := newApp(t)
	file := "---\ntitle: Unsafe\nslug: unsafe\n---\n" +
		"[a](javascript:alert(1)) [b](data:text/html,x) [c](//evil.example) <img src=x onerror=alert(1)>text\n\n" +
		"<script>alert(1)</script>\n\n<iframe src=//evil.example></iframe>\n\n" +
		`<!-- sill:block {"_type":"importedHtml","html":"<script>alert(2)</script>"} -->` + "\n\n" +
		`<!-- sill:block {"_type":"block","markDefs":[{"_type":"link","_key":"l","href":"javascript:alert(3)"}],"children":[{"_type":"span","text":"d","marks":["l"]}]} -->` + "\n"
	status, raw := importMarkdown(t, app, adminToken, file)
	var got struct{ Data content.Entry }
	if err := json.Unmarshal(raw, &got); err != nil || status != http.StatusCreated {
		t.Fatalf("import = %d %s", status, raw)
	}
	if status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries/"+got.Data.ID.String()+"/status", adminToken, `{"status":"published"}`); status != http.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	status, public := request(t, app, http.MethodGet, "/api/public/v1/entries/post/en/unsafe", "", "")
	if status != http.StatusOK || !strings.Contains(string(public), `"text"`) {
		t.Fatalf("public entry = %d %s", status, public)
	}
	for _, bad := range []string{"script", "alert", "data:", "evil.example", "iframe", "onerror", "importedHtml"} {
		if strings.Contains(string(public), bad) {
			t.Errorf("the public entry has %q: %s", bad, public)
		}
	}
}

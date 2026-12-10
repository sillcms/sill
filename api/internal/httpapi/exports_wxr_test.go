package httpapi_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/exports"
)

type wxrFile struct {
	Items []struct {
		Title    string `xml:"title"`
		Content  string `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
		Excerpt  string `xml:"http://wordpress.org/export/1.2/excerpt/ encoded"`
		PostID   int    `xml:"http://wordpress.org/export/1.2/ post_id"`
		Name     string `xml:"http://wordpress.org/export/1.2/ post_name"`
		Status   string `xml:"http://wordpress.org/export/1.2/ status"`
		Type     string `xml:"http://wordpress.org/export/1.2/ post_type"`
		URL      string `xml:"http://wordpress.org/export/1.2/ attachment_url"`
		PostMeta []struct {
			Key   string `xml:"http://wordpress.org/export/1.2/ meta_key"`
			Value string `xml:"http://wordpress.org/export/1.2/ meta_value"`
		} `xml:"http://wordpress.org/export/1.2/ postmeta"`
	} `xml:"channel>item"`
}

func startExport(t *testing.T, app *fiber.App, body string) exports.Run {
	t.Helper()
	status, out := request(t, app, http.MethodPost, "/api/v1/admin/exports", adminToken, body)
	if status != http.StatusAccepted {
		t.Fatalf("POST %s = %d %s, want 202", body, status, out)
	}
	return dataOf[exports.Run](t, out)
}

func TestExportWXRWithMedia(t *testing.T) {
	app, pool, driver := newExportApp(t)
	cover, pending := uuid.New(), uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, alt, status)
		VALUES ($1, $2, 'c.png', 'image/png', 1, '', 'A cover', 'live'), ($3, $4, 'p.png', 'image/png', 1, '', '', 'pending')`,
		cover, "2026/c-"+cover.String()+".png", pending, "2026/p-"+pending.String()+".png"); err != nil {
		t.Fatal(err)
	}
	createEntryWithStatus(t, app, `{"type":"post","slug":"wxr-one","lang":"en","title":"One & <Two>","excerpt":"Ends ]]> here","cover_media_id":"`+cover.String()+`",
		"body":[{"_type":"block","style":"h2","children":[{"_type":"span","text":"Hi ]]> there","marks":["strong"]}]},
			{"_type":"block","listItem":"bullet","children":[{"_type":"span","text":"a"}]},
			{"_type":"block","listItem":"bullet","children":[{"_type":"span","text":"b"}]},
			{"_type":"image","src":"/media/x.png","alt":"X","width":2,"height":1}]}`, "published")
	createEntryWithStatus(t, app, `{"type":"page","slug":"wxr-draft","lang":"en","title":"Draft"}`, "draft")

	run := startExport(t, app, `{"format":"wxr","include_media":true}`)
	if run.Format != "wxr" || !run.Filters.IncludeMedia || run.Total != 1 {
		t.Fatalf("new run = %+v, want wxr with media and 1 entry", run)
	}
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/xml" ||
		!strings.HasSuffix(resp.Header.Get("Content-Disposition"), `.xml"`) {
		t.Fatalf("download = %d %v", resp.StatusCode, resp.Header)
	}
	var doc wxrFile
	if err := xml.Unmarshal(file, &doc); err != nil {
		t.Fatalf("export is not well-formed XML: %v\n%s", err, file)
	}
	if len(doc.Items) != 2 {
		t.Fatalf("items = %d, want the live attachment and the published post:\n%s", len(doc.Items), file)
	}
	att, post := doc.Items[0], doc.Items[1]
	if att.Type != "attachment" || att.URL != "https://site.example/media/2026/c-"+cover.String()+".png" {
		t.Fatalf("attachment = %+v", att)
	}
	if post.Type != "post" || post.Name != "wxr-one" || post.Status != "publish" || post.Title != "One & <Two>" || post.Excerpt != "Ends ]]> here" {
		t.Fatalf("post = %+v", post)
	}
	wantHTML := `<h2><strong>Hi ]]&gt; there</strong></h2><ul><li>a</li><li>b</li></ul>` +
		`<figure><img src="https://site.example/media/x.png" alt="X" width="2" height="1"></figure>`
	if post.Content != wantHTML {
		t.Fatalf("content = %q\nwant      %q", post.Content, wantHTML)
	}
	meta := map[string]string{}
	for _, m := range post.PostMeta {
		meta[m.Key] = m.Value
	}
	if meta["_thumbnail_id"] != "1" || att.PostID != 1 || meta["_sill_lang"] != "en" {
		t.Fatalf("post meta = %v, want the cover to point at attachment 1", meta)
	}
}

func TestExportJSONWithMediaIsZip(t *testing.T) {
	app, pool, driver := newExportApp(t)
	cover := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256)
		VALUES ($1, $2, 'c.png', 'image/png', 1, '')`, cover, "2026/c-"+cover.String()+".png"); err != nil {
		t.Fatal(err)
	}
	createEntryWithStatus(t, app, `{"type":"post","slug":"zip-one","lang":"en","title":"One"}`, "published")

	run := startExport(t, app, `{"format":"json","include_media":true}`)
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("download = %d %v", resp.StatusCode, resp.Header)
	}
	zr, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name], err = io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"entries.jsonl", "media.jsonl"}) {
		t.Fatalf("zip holds %v", names)
	}
	if !bytes.Contains(files["entries.jsonl"], []byte(`"slug":"zip-one"`)) {
		t.Fatalf("entries.jsonl = %s", files["entries.jsonl"])
	}
	var m struct {
		ID  uuid.UUID `json:"id"`
		URL string    `json:"url"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(files["media.jsonl"]), &m); err != nil || m.ID != cover {
		t.Fatalf("media.jsonl = %s (%v)", files["media.jsonl"], err)
	}
}

package httpapi_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/exports"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

type wxrFile struct {
	Authors []struct {
		Name string `xml:"http://wordpress.org/export/1.2/ author_display_name"`
	} `xml:"channel>author"`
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

// putMedia stores a live media file and its record and returns its id and key.
func putMedia(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, name, data string) (uuid.UUID, string) {
	t.Helper()
	id := uuid.New()
	key := "2026/" + id.String() + "-" + name
	if err := driver.Put(t.Context(), key, strings.NewReader(data), int64(len(data)), "image/png"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, alt, status)
		VALUES ($1, $2, $3, 'image/png', $4, '', 'Alt '||$3, 'live')`, id, key, name, len(data)); err != nil {
		t.Fatal(err)
	}
	return id, key
}

func unzip(t *testing.T, file []byte) map[string][]byte {
	t.Helper()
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
	return files
}

// checkManifest checks manifest.json lists every other file with its real
// digest, and returns the listed paths sorted.
func checkManifest(t *testing.T, files map[string][]byte) []string {
	t.Helper()
	var m exports.Manifest
	if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
		t.Fatalf("manifest.json = %s (%v)", files["manifest.json"], err)
	}
	var paths []string
	for _, f := range m.Files {
		sum := sha256.Sum256(files[f.Path])
		if f.SHA256 != hex.EncodeToString(sum[:]) || f.Size != int64(len(files[f.Path])) {
			t.Errorf("manifest %s = %s/%d, file is %x/%d", f.Path, f.SHA256, f.Size, sum, len(files[f.Path]))
		}
		paths = append(paths, f.Path)
	}
	slices.Sort(paths)
	if len(paths) != len(files)-1 {
		t.Errorf("manifest lists %v, zip holds %d files besides it", paths, len(files)-1)
	}
	return paths
}

func TestExportWXRWithMediaIsZip(t *testing.T) {
	app, pool, driver := newExportApp(t)
	cover, coverKey := putMedia(t, pool, driver, "c.png", "cover bytes")
	_, bodyKey := putMedia(t, pool, driver, "b.png", "body bytes")
	putMedia(t, pool, driver, "unused.png", "not exported")
	createEntryWithStatus(t, app, `{"type":"post","slug":"wxr-one","lang":"en","title":"One & <Two>","excerpt":"Ends ]]> here","cover_media_id":"`+cover.String()+`",
		"body":[{"_type":"block","style":"h2","children":[{"_type":"span","text":"Hi ]]> there","marks":["strong"]}]},
			{"_type":"block","listItem":"bullet","children":[{"_type":"span","text":"a"}]},
			{"_type":"block","listItem":"bullet","children":[{"_type":"span","text":"b"}]},
			{"_type":"image","src":"/media/`+bodyKey+`","alt":"X","width":2,"height":1}]}`, "published")
	createEntryWithStatus(t, app, `{"type":"page","slug":"wxr-draft","lang":"en","title":"Draft"}`, "draft")

	run := startExport(t, app, `{"format":"wxr","include_media":true}`)
	if run.Format != "wxr" || !run.Filters.IncludeMedia || run.Total != 1 {
		t.Fatalf("new run = %+v, want wxr with media and 1 entry", run)
	}
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/zip" ||
		!strings.HasSuffix(resp.Header.Get("Content-Disposition"), `.zip"`) {
		t.Fatalf("download = %d %v", resp.StatusCode, resp.Header)
	}
	files := unzip(t, file)
	paths := checkManifest(t, files)
	want := []string{"export.xml", "media/" + coverKey, "media/" + bodyKey}
	slices.Sort(want)
	if !slices.Equal(paths, want) {
		t.Fatalf("zip holds %v, want %v: only the media the entry uses", paths, want)
	}
	if string(files["media/"+coverKey]) != "cover bytes" {
		t.Fatalf("cover file = %q", files["media/"+coverKey])
	}
	var doc wxrFile
	if err := xml.Unmarshal(files["export.xml"], &doc); err != nil {
		t.Fatalf("export is not well-formed XML: %v\n%s", err, files["export.xml"])
	}
	if len(doc.Items) != 3 {
		t.Fatalf("items = %d, want two attachments and the published post:\n%s", len(doc.Items), files["export.xml"])
	}
	post := doc.Items[2]
	if post.Type != "post" || post.Name != "wxr-one" || post.Status != "publish" || post.Title != "One & <Two>" || post.Excerpt != "Ends ]]> here" {
		t.Fatalf("post = %+v", post)
	}
	wantHTML := `<h2><strong>Hi ]]&gt; there</strong></h2><ul><li>a</li><li>b</li></ul>` +
		`<figure><img src="https://site.example/media/` + bodyKey + `" alt="X" width="2" height="1"></figure>`
	if post.Content != wantHTML {
		t.Fatalf("content = %q\nwant      %q", post.Content, wantHTML)
	}
	meta := map[string]string{}
	for _, m := range post.PostMeta {
		meta[m.Key] = m.Value
	}
	var att = doc.Items[0]
	if doc.Items[1].URL == "https://site.example/media/"+coverKey {
		att = doc.Items[1]
	}
	attMeta := map[string]string{}
	for _, m := range att.PostMeta {
		attMeta[m.Key] = m.Value
	}
	if att.Type != "attachment" || att.URL != "https://site.example/media/"+coverKey || attMeta["_wp_attached_file"] != coverKey {
		t.Fatalf("cover attachment = %+v", att)
	}
	if meta["_thumbnail_id"] != strconv.Itoa(att.PostID) || meta["_sill_lang"] != "en" {
		t.Fatalf("post meta = %v, want the cover to point at attachment %d", meta, att.PostID)
	}
}

func TestExportJSONWithMediaIsZip(t *testing.T) {
	app, pool, driver := newExportApp(t)
	cover, coverKey := putMedia(t, pool, driver, "c.png", "cover bytes")
	putMedia(t, pool, driver, "unused.png", "not exported")
	createEntryWithStatus(t, app, `{"type":"post","slug":"zip-one","lang":"en","title":"One","cover_media_id":"`+cover.String()+`"}`, "published")

	run := startExport(t, app, `{"format":"json","include_media":true}`)
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("download = %d %v", resp.StatusCode, resp.Header)
	}
	files := unzip(t, file)
	if paths := checkManifest(t, files); !slices.Equal(paths, []string{"entries.jsonl", "media.jsonl", "media/" + coverKey}) {
		t.Fatalf("zip holds %v", paths)
	}
	if !bytes.Contains(files["entries.jsonl"], []byte(`"slug":"zip-one"`)) {
		t.Fatalf("entries.jsonl = %s", files["entries.jsonl"])
	}
	var m struct {
		ID  uuid.UUID `json:"id"`
		URL string    `json:"url"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(files["media.jsonl"]), &m); err != nil || m.ID != cover {
		t.Fatalf("media.jsonl = %s (%v), want only the cover", files["media.jsonl"], err)
	}
}

func TestExportWXRResolvesMediaText(t *testing.T) {
	app, pool, driver := newExportApp(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	mediaID, key := putMedia(t, pool, driver, "cat.png", "cat bytes")
	if _, err := pool.Exec(t.Context(), `UPDATE media SET alt = 'default cat', caption = 'default caption' WHERE id = $1`, mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO media_translations (media_id, lang, alt, caption) VALUES ($1, 'de', 'de cat', 'de caption')`, mediaID); err != nil {
		t.Fatal(err)
	}
	src := "/media/" + key
	createEntryWithStatus(t, app, `{"type":"post","slug":"wxr-media-text","lang":"de","title":"Media text",
		"body":[{"_type":"image","src":"`+src+`","alt":"","width":640.0,"height":480.0},
			{"_type":"image","src":"`+src+`","alt":"","decorative":true,"width":641.0,"height":481.0},
			{"_type":"gallery","caption":"Gallery caption","images":[
				{"src":"`+src+`","alt":"","width":642.0,"height":482.0},
				{"src":"`+src+`","alt":"Explicit","caption":"Explicit caption","width":643,"height":483}]}]}`, "published")

	run := startExport(t, app, `{"format":"wxr","include_media":true}`)
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download = %d", resp.StatusCode)
	}
	files := unzip(t, file)
	if _, ok := files["media/"+key]; !ok {
		t.Fatalf("zip holds %v, want the body image despite its integral float dimensions", slices.Sorted(maps.Keys(files)))
	}
	var doc wxrFile
	if err := xml.Unmarshal(files["export.xml"], &doc); err != nil {
		t.Fatalf("export is not well-formed XML: %v\n%s", err, files["export.xml"])
	}
	if len(doc.Items) != 2 {
		t.Fatalf("items = %d, want one attachment and the post", len(doc.Items))
	}
	content := doc.Items[1].Content
	if !strings.Contains(content, `alt="de cat" width="640" height="480"`) {
		t.Fatalf("content = %q, want the library alt and integral dimensions on the image", content)
	}
	if got := strings.Count(content, `alt="de cat"`); got != 2 {
		t.Fatalf("library alt count = %d, want the image and gallery fallback only; content %q", got, content)
	}
	if got := strings.Count(content, "<figcaption>de caption</figcaption>"); got != 3 {
		t.Fatalf("library caption count = %d, want it on the image, decorative image and gallery image; content %q", got, content)
	}
	if !strings.Contains(content, `alt="Explicit"`) || !strings.Contains(content, "<figcaption>Explicit caption</figcaption>") {
		t.Fatalf("content = %q, want explicit image text to win over the library text", content)
	}
	if strings.Contains(content, `decorative=`) || !strings.Contains(content, `alt="" width="641" height="481"`) {
		t.Fatalf("content = %q, want the decorative image to keep empty alt", content)
	}
}

func TestExportMediaZipIncludesLinkedFiles(t *testing.T) {
	app, pool, driver := newExportApp(t)
	_, inlineKey := putMedia(t, pool, driver, "book.pdf", "inline pdf")
	_, buttonKey := putMedia(t, pool, driver, "button.pdf", "button pdf")
	_, ogKey := putMedia(t, pool, driver, "share.png", "share image")
	createEntryWithStatus(t, app, `{"type":"post","slug":"wxr-linked-media","lang":"en","title":"Linked media",
		"seo":{"og_image":"https://site.example/media/`+ogKey+`"},
		"body":[{"_type":"block","markDefs":[{"_key":"pdf","_type":"link","href":"/media/`+inlineKey+`?download=1"}],
			"children":[{"_type":"span","text":"book","marks":["pdf"]}]},
			{"_type":"button","text":"Download","href":"https://site.example/media/`+buttonKey+`#page=1"}]}`, "published")

	run := startExport(t, app, `{"format":"wxr","include_media":true}`)
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download = %d", resp.StatusCode)
	}
	paths := checkManifest(t, unzip(t, file))
	want := []string{"export.xml", "media/" + inlineKey, "media/" + buttonKey, "media/" + ogKey}
	slices.Sort(want)
	if !slices.Equal(paths, want) {
		t.Fatalf("zip holds %v, want linked and absolute media %v", paths, want)
	}
}

func TestExportWXRAuthorUsesPublicDisplayName(t *testing.T) {
	app, pool, driver := newExportApp(t)
	author := testdb.User(t, pool, "author")
	if _, err := pool.Exec(t.Context(), `UPDATE users SET name = 'Legal Name', display_name = 'Public Name' WHERE id = $1`, author); err != nil {
		t.Fatal(err)
	}
	createEntryWithStatus(t, app, `{"type":"post","slug":"wxr-author","lang":"en","title":"Author","author_id":"`+author.String()+`"}`, "published")

	run := startExport(t, app, `{"format":"wxr"}`)
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download = %d", resp.StatusCode)
	}
	var doc wxrFile
	if err := xml.Unmarshal(file, &doc); err != nil {
		t.Fatalf("export is not well-formed XML: %v\n%s", err, file)
	}
	if len(doc.Authors) != 1 || doc.Authors[0].Name != "Public Name" {
		t.Fatalf("authors = %+v, want the public display name", doc.Authors)
	}
	if strings.Contains(string(file), "Legal Name") {
		t.Fatalf("export leaks the account name:\n%s", file)
	}
}

func TestExportWXRFiltersLanguagesAndPrivate(t *testing.T) {
	app, pool, driver := newExportApp(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	createEntryWithStatus(t, app, `{"type":"post","slug":"en-pub","lang":"en","title":"EN"}`, "published")
	createEntryWithStatus(t, app, `{"type":"post","slug":"en-private","lang":"en","title":"Private"}`, "private")
	createEntryWithStatus(t, app, `{"type":"post","slug":"de-pub","lang":"de","title":"DE"}`, "published")
	parent, enCat, deCat := uuid.New(), uuid.New(), uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group, parent_id) VALUES
		($1, 'category', 'en', 'news', 'News', $1, NULL), ($2, 'category', 'en', 'local', 'Local', $2, $1),
		($3, 'tag', 'de', 'nur-de', 'Nur DE', $3, NULL)`, parent, enCat, deCat); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO entry_terms (entry_id, term_id)
		SELECT id, $1::uuid FROM entries WHERE slug = 'en-pub' UNION ALL SELECT id, $2::uuid FROM entries WHERE slug = 'de-pub'`, enCat, deCat); err != nil {
		t.Fatal(err)
	}

	export := func(body string) (wxrFile, string) {
		run := startExport(t, app, body)
		if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
			t.Fatalf("run export job: %v", err)
		}
		resp, file := download(t, app, run.ID.String(), adminToken)
		if resp.Header.Get("Content-Type") != "application/xml" {
			t.Fatalf("download = %d %v", resp.StatusCode, resp.Header)
		}
		var doc wxrFile
		if err := xml.Unmarshal(file, &doc); err != nil {
			t.Fatalf("export is not well-formed XML: %v\n%s", err, file)
		}
		return doc, string(file)
	}
	slugs := func(doc wxrFile) []string {
		var out []string
		for _, it := range doc.Items {
			out = append(out, it.Name)
		}
		slices.Sort(out)
		return out
	}

	doc, file := export(`{"format":"wxr","langs":["en"]}`)
	if got := slugs(doc); !slices.Equal(got, []string{"en-pub"}) {
		t.Fatalf("en export holds %v, want only the public English entry", got)
	}
	if !strings.Contains(file, "<wp:term_slug><![CDATA[news]]></wp:term_slug>") ||
		!strings.Contains(file, "<wp:term_parent><![CDATA[news]]></wp:term_parent>") || strings.Contains(file, "nur-de") {
		t.Fatalf("en export terms wrong, want local under news and no German tag:\n%s", file)
	}
	if !strings.Contains(file, `<category domain="category" nicename="local"><![CDATA[Local]]></category>`) {
		t.Fatalf("en-pub has no category:\n%s", file)
	}
	if !strings.Contains(file, "<wp:author>") || strings.Contains(file, "@") {
		t.Fatalf("want the entry's author without an email address:\n%s", file)
	}

	doc, _ = export(`{"format":"wxr","include_drafts":true}`)
	if got := slugs(doc); !slices.Equal(got, []string{"de-pub", "en-private", "en-pub"}) {
		t.Fatalf("export with include_drafts holds %v, want the private entry too", got)
	}
}

// putReplacedMedia stores a file that was replaced once: its row and bytes are
// at <id>-1.png, and the key it had before is returned for entries to link.
func putReplacedMedia(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, data string) (id uuid.UUID, oldKey, key string) {
	t.Helper()
	id = uuid.New()
	oldKey, key = "2026/11/"+id.String()+".png", "2026/12/"+id.String()+"-1.png"
	if err := driver.Put(t.Context(), key, strings.NewReader(data), int64(len(data)), "image/png"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, alt, status)
		VALUES ($1, $2, 'b.png', 'image/png', $3, '', 'Library alt', 'live')`, id, key, len(data)); err != nil {
		t.Fatal(err)
	}
	return id, oldKey, key
}

// An entry saved before its image was replaced links the old key. The export
// must still carry the file, and link it at its current key.
func TestExportFollowsAReplacedFile(t *testing.T) {
	app, pool, driver := newExportApp(t)
	id, oldKey, key := putReplacedMedia(t, pool, driver, "new bytes")
	createEntryWithStatus(t, app, `{"type":"post","slug":"replaced","lang":"en","title":"Replaced",
		"body":[{"_type":"image","src":"/media/`+oldKey+`","alt":"","width":2,"height":1}],
		"seo":{"og_image":"/media/`+oldKey+`"}}`, "published")

	for _, format := range []string{"json", "wxr"} {
		run := startExport(t, app, `{"format":"`+format+`","include_media":true}`)
		if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
			t.Fatalf("%s: run export job: %v", format, err)
		}
		_, file := download(t, app, run.ID.String(), adminToken)
		files := unzip(t, file)
		checkManifest(t, files)
		if string(files["media/"+key]) != "new bytes" {
			t.Fatalf("%s: zip holds %v, want the replaced file at media/%s", format, slices.Sorted(maps.Keys(files)), key)
		}
		entries := files["entries.jsonl"]
		if format == "wxr" {
			entries = files["export.xml"]
			if !bytes.Contains(entries, []byte(`alt="Library alt"`)) {
				t.Errorf("wxr: export.xml lacks the library alt text:\n%s", entries)
			}
		} else {
			var m struct {
				ID  uuid.UUID `json:"id"`
				URL string    `json:"url"`
			}
			if err := json.Unmarshal(bytes.TrimSpace(files["media.jsonl"]), &m); err != nil || m.ID != id || m.URL != "/media/"+key {
				t.Errorf("json: media.jsonl = %s (%v), want the replaced file", files["media.jsonl"], err)
			}
		}
		if bytes.Contains(entries, []byte(oldKey)) || bytes.Count(entries, []byte(key)) < 2 {
			t.Errorf("%s: entries link the old key or miss the current one (body and share image):\n%s", format, entries)
		}
	}
}

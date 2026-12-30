package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/config"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/exports"
	"gocms/api/internal/media"
	"gocms/api/internal/model"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func testPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	return testPNGSize(t, c, 3, 2)
}

func testPNGSize(t *testing.T, c color.RGBA, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

type bundleEntrySnapshot struct {
	Status    string
	Title     string
	Body      any
	SEO       any
	Fields    any
	Cover     *uuid.UUID
	Excerpt   string
	Published string
	Refs      []string
}

type bundleMediaSnapshot struct {
	ID      uuid.UUID
	Key     string
	MIME    string
	Size    int64
	SHA256  string
	Alt     string
	Caption string
	Texts   map[string][2]string
}

func TestEntriesImportBundleExportRoundTripAndRerun(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `DELETE FROM export_runs`); err != nil {
		t.Fatal(err)
	}

	m := eventModel(t, model.Media("poster"))
	declared := content.DeclaredModel
	content.DeclaredModel = func() *model.Model { return m }
	t.Cleanup(func() { content.DeclaredModel = declared })
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}

	sourceDriver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notifier := deploy.NotifierFunc(deploy.RecordTagsTx)
	contentStore := content.NewStore(pool, notifier).WithModel(m)
	mediaStore := media.NewStore(pool, sourceDriver, notifier, nil)
	cover, err := mediaStore.Create(ctx, "cover.png", "Default cover alt", "Default cover caption", nil,
		bytes.NewReader(testPNG(t, color.RGBA{R: 180, G: 20, B: 20, A: 255})), 1<<20, nil)
	if err != nil {
		t.Fatalf("create cover: %v", err)
	}
	poster, err := mediaStore.Create(ctx, "poster.png", "Default poster alt", "Default poster caption", nil,
		bytes.NewReader(testPNG(t, color.RGBA{R: 20, G: 20, B: 180, A: 255})), 1<<20, nil)
	if err != nil {
		t.Fatalf("create poster: %v", err)
	}
	// Only a nested section shows these two, so the export finds them there or
	// not at all.
	cardImage, err := mediaStore.Create(ctx, "card.png", "Default card alt", "", nil,
		bytes.NewReader(testPNG(t, color.RGBA{R: 20, G: 180, B: 20, A: 255})), 1<<20, nil)
	if err != nil {
		t.Fatalf("create card image: %v", err)
	}
	logo, err := mediaStore.Create(ctx, "logo.png", "Default logo alt", "", nil,
		bytes.NewReader(testPNG(t, color.RGBA{R: 180, G: 180, B: 20, A: 255})), 1<<20, nil)
	if err != nil {
		t.Fatalf("create logo: %v", err)
	}
	share, err := mediaStore.Create(ctx, "share.png", "Default share alt", "", nil,
		bytes.NewReader(testPNG(t, color.RGBA{R: 20, G: 180, B: 180, A: 255})), 1<<20, nil)
	if err != nil {
		t.Fatalf("create share image: %v", err)
	}
	icon, err := mediaStore.Create(ctx, "icon.png", "Default icon alt", "", nil,
		bytes.NewReader(testPNGSize(t, color.RGBA{R: 180, G: 20, B: 180, A: 255}, 512, 512)), 1<<20, nil)
	if err != nil {
		t.Fatalf("create site icon: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO site_settings (id, seo_share_image_id, site_icon_id) VALUES (true, $1, $2)`, share.ID, icon.ID); err != nil {
		t.Fatalf("choose media settings: %v", err)
	}
	for _, row := range []struct {
		id           uuid.UUID
		alt, caption string
	}{
		{cover.ID, "German cover alt", "German cover caption"},
		{poster.ID, "German poster alt", "German poster caption"},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO media_translations (media_id, lang, alt, caption) VALUES ($1, 'de', $2, $3)`,
			row.id, row.alt, row.caption); err != nil {
			t.Fatalf("add media translation: %v", err)
		}
	}

	mediaURL := func(key string) string { return "/media/" + key }
	image := func(key, alt string) string {
		return `{"src":"` + mediaURL(key) + `","alt":"` + alt + `","width":3,"height":2}`
	}
	card := func(key, title string) string {
		return `{"title":"` + title + `","text":"Card text","image":` + image(key, title+" image") + `,"href":"/card/"}`
	}
	body := json.RawMessage(`[
		{"_type":"image","src":"` + mediaURL(cover.StorageKey) + `","alt":"Embedded cover alt","caption":"Embedded cover caption","width":3,"height":2},
		{"_type":"sectionHero","heading":"Welcome","image":` + image(cover.StorageKey, "Hero alt") + `},
		{"_type":"sectionCards","cards":[` + card(cardImage.StorageKey, "One") + `,` + card(poster.StorageKey, "Two") + `]},
		{"_type":"sectionLogos","logos":[{"src":"` + mediaURL(logo.StorageKey) + `","alt":"Logo alt","width":3,"height":2}]}
	]`)
	excerpt := "Bundle excerpt"
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	entry, err := contentStore.Create(ctx, content.Input{
		Type: "event", Slug: "launch", Lang: "en", Title: "Launch", Body: body,
		SEO:          json.RawMessage(`{"description":"Launch description","og_image":"` + mediaURL(cover.StorageKey) + `"}`),
		CoverMediaID: content.OptionalID{Set: true, ID: &cover.ID}, Excerpt: &excerpt,
		Fields: json.RawMessage(`{"poster":"` + poster.ID.String() + `"}`),
	}, author)
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	if _, err := contentStore.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatalf("publish entry: %v", err)
	}

	bundle := writeExportBundle(t, pool, contentStore, sourceDriver)
	wantEntries := snapshotBundleEntries(t, pool)
	wantMedia := snapshotBundleMedia(t, pool)
	if manifest := readTestManifest(t, bundle); manifest.SiteURL != "https://source.example" || manifest.DefaultLang != "en" {
		t.Errorf("manifest names site %q and default language %q, want those of the exporting site", manifest.SiteURL, manifest.DefaultLang)
	}
	var mediaSettings struct {
		DefaultShareImageID *uuid.UUID `json:"default_share_image_id"`
		SiteIconID          *uuid.UUID `json:"site_icon_id"`
	}
	readBundleJSON(t, bundle, "manifest.json", &mediaSettings)
	if mediaSettings.DefaultShareImageID == nil || *mediaSettings.DefaultShareImageID != share.ID || mediaSettings.SiteIconID == nil || *mediaSettings.SiteIconID != icon.ID {
		t.Errorf("manifest media settings = %v, %v; want %s, %s", mediaSettings.DefaultShareImageID, mediaSettings.SiteIconID, share.ID, icon.ID)
	}

	testdb.Reset(t, pool)
	targetDir := t.TempDir()
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", targetDir)
	t.Setenv("SITE_URL", "https://target.example")

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "import", "--bundle", bundle}, &stdout, &stderr); code != 0 {
		t.Fatalf("bundle import code = %d, stderr %q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "imported 1 entries and 6 media files" {
		t.Fatalf("bundle import stdout = %q", stdout.String())
	}
	gotEntries := snapshotBundleEntries(t, pool)
	if !reflect.DeepEqual(gotEntries, wantEntries) {
		t.Errorf("entries after bundle import = %+v, want %+v", gotEntries, wantEntries)
	}
	gotMedia := snapshotBundleMedia(t, pool)
	if !reflect.DeepEqual(gotMedia, wantMedia) {
		t.Errorf("media after bundle import = %+v, want %+v", gotMedia, wantMedia)
	}
	var gotShare, gotIcon *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT seo_share_image_id, site_icon_id FROM site_settings`).Scan(&gotShare, &gotIcon); err != nil {
		t.Fatal(err)
	}
	if gotShare == nil || *gotShare != share.ID || gotIcon == nil || *gotIcon != icon.ID {
		t.Errorf("media settings after bundle import = %v, %v; want %s, %s", gotShare, gotIcon, share.ID, icon.ID)
	}
	for _, row := range wantMedia {
		stored, err := storage.NewLocal(targetDir)
		if err != nil {
			t.Fatal(err)
		}
		r, err := stored.Open(ctx, row.Key)
		if err != nil {
			t.Errorf("open imported object %s: %v", row.Key, err)
			continue
		}
		sum := sha256.New()
		if _, err := io.Copy(sum, r); err != nil {
			t.Errorf("read imported object %s: %v", row.Key, err)
		}
		_ = r.Close()
		if got := hex.EncodeToString(sum.Sum(nil)); got != row.SHA256 {
			t.Errorf("imported object %s sha256 = %s, want %s", row.Key, got, row.SHA256)
		}
	}

	var entriesCount, mediaCount, translationCount, deployJobs int
	counts := func() {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM entries), (SELECT count(*) FROM media),
			(SELECT count(*) FROM media_translations), (SELECT count(*) FROM river_job WHERE kind = 'static_deploy')`).
			Scan(&entriesCount, &mediaCount, &translationCount, &deployJobs); err != nil {
			t.Fatal(err)
		}
	}
	counts()
	beforeEntries, beforeMedia, beforeTranslations, beforeJobs := entriesCount, mediaCount, translationCount, deployJobs
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"entries", "import", "--bundle", bundle}, &stdout, &stderr); code != 0 {
		t.Fatalf("second bundle import code = %d, stderr %q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "imported 0 entries and 0 media files" {
		t.Errorf("second bundle import stdout = %q", stdout.String())
	}
	counts()
	if entriesCount != beforeEntries || mediaCount != beforeMedia || translationCount != beforeTranslations || deployJobs != beforeJobs {
		t.Errorf("second import counts entries/media/translations/jobs = %d/%d/%d/%d, want unchanged %d/%d/%d/%d",
			entriesCount, mediaCount, translationCount, deployJobs, beforeEntries, beforeMedia, beforeTranslations, beforeJobs)
	}
}

func writeExportBundle(t *testing.T, pool *pgxpool.Pool, contentStore *content.Store, driver storage.Driver) string {
	t.Helper()
	ctx := t.Context()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	run, err := exports.NewStore(pool, jobs, driver).Create(ctx, uuid.Nil, exports.Input{
		Format:  "json",
		Filters: exports.Filters{IncludeMedia: true},
	})
	if err != nil {
		t.Fatalf("create export run: %v", err)
	}
	worker := exports.NewWorker(pool, contentStore, driver, "https://source.example")
	err = worker.Work(ctx, &river.Job[exports.RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: exports.MaxAttempts},
		Args:   exports.RunArgs{RunID: run.ID},
	})
	if err != nil {
		t.Fatalf("run export: %v", err)
	}
	var key string
	if err := pool.QueryRow(ctx, `SELECT file_key FROM export_runs WHERE id = $1`, run.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	r, err := driver.Open(ctx, key)
	if err != nil {
		t.Fatalf("open export: %v", err)
	}
	data, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	path := filepath.Join(t.TempDir(), "bundle.zip")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readTestManifest(t *testing.T, bundle string) exports.Manifest {
	t.Helper()
	var manifest exports.Manifest
	readBundleJSON(t, bundle, "manifest.json", &manifest)
	return manifest
}

func readBundleJSON(t *testing.T, bundle, name string, out any) {
	t.Helper()
	zr, err := zip.OpenReader(bundle)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	r, err := zr.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := json.NewDecoder(r).Decode(out); err != nil {
		t.Fatal(err)
	}
}

func snapshotBundleEntries(t *testing.T, pool *pgxpool.Pool) map[string]bundleEntrySnapshot {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT type,lang,slug,status,title,body,seo,fields,published_at,cover_media_id,excerpt FROM entries ORDER BY type,lang,slug`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bundleEntrySnapshot{}
	for rows.Next() {
		var typ, lang, slug string
		var snap bundleEntrySnapshot
		var body, seo, fields json.RawMessage
		var published *time.Time
		if err := rows.Scan(&typ, &lang, &slug, &snap.Status, &snap.Title, &body, &seo, &fields, &published, &snap.Cover, &snap.Excerpt); err != nil {
			t.Fatal(err)
		}
		snap.Body = jsonValue(t, body)
		snap.SEO = jsonValue(t, seo)
		snap.Fields = jsonValue(t, fields)
		if published != nil {
			snap.Published = published.UTC().Format(time.RFC3339Nano)
		}
		snap.Refs = sortedMediaRefs(body, seo)
		out[typ+"/"+lang+"/"+slug] = snap
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func snapshotBundleMedia(t *testing.T, pool *pgxpool.Pool) map[uuid.UUID]bundleMediaSnapshot {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT id,storage_key,mime,size,sha256,alt,caption FROM media ORDER BY created_at,id`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uuid.UUID]bundleMediaSnapshot{}
	for rows.Next() {
		var row bundleMediaSnapshot
		if err := rows.Scan(&row.ID, &row.Key, &row.MIME, &row.Size, &row.SHA256, &row.Alt, &row.Caption); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		row.Texts = map[string][2]string{}
		out[row.ID] = row
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	texts, err := pool.Query(t.Context(), `SELECT media_id,lang,alt,caption FROM media_translations ORDER BY media_id,lang`)
	if err != nil {
		t.Fatal(err)
	}
	defer texts.Close()
	for texts.Next() {
		var id uuid.UUID
		var lang, alt, caption string
		if err := texts.Scan(&id, &lang, &alt, &caption); err != nil {
			t.Fatal(err)
		}
		row := out[id]
		row.Texts[lang] = [2]string{alt, caption}
		out[id] = row
	}
	if err := texts.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func sortedMediaRefs(raws ...json.RawMessage) []string {
	var refs []string
	var walk func(any)
	walk = func(value any) {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				walk(item)
			}
		case map[string]any:
			for key, item := range value {
				if key == "src" || key == "href" || key == "url" || key == "og_image" {
					if text, ok := item.(string); ok && strings.HasPrefix(text, "/media/") {
						refs = append(refs, text)
					}
				}
				walk(item)
			}
		}
	}
	for _, raw := range raws {
		var value any
		if err := json.Unmarshal(raw, &value); err == nil {
			walk(value)
		}
	}
	slices.Sort(refs)
	return refs
}

type testBundleFile struct {
	path string
	data []byte
}

type testBundleSettings struct {
	shareImage *uuid.UUID
	siteIcon   *uuid.UUID
}

func writeTestBundle(t *testing.T, dir string, entries string, rows []media.BundleMedia, files []testBundleFile, extra map[string][]byte, chosen ...testBundleSettings) {
	t.Helper()
	manifest := exports.Manifest{Format: "json", CreatedAt: time.Now().UTC(), SiteURL: "https://source.example", DefaultLang: "en", Entries: len(bytes.Split(bytes.TrimSpace([]byte(entries)), []byte("\n")))}
	if len(chosen) != 0 {
		manifest.DefaultShareImageID = chosen[0].shareImage
		manifest.SiteIconID = chosen[0].siteIcon
	}
	if strings.TrimSpace(entries) == "" {
		manifest.Entries = 0
	}
	mediaJSON := bytes.Buffer{}
	encoder := json.NewEncoder(&mediaJSON)
	for _, row := range rows {
		if err := encoder.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	all := append([]testBundleFile{{path: "entries.jsonl", data: []byte(entries)}, {path: "media.jsonl", data: mediaJSON.Bytes()}}, files...)
	for path, data := range extra {
		all = append(all, testBundleFile{path: path, data: data})
	}
	for _, file := range all {
		if strings.HasPrefix(file.path, "media/") {
			for _, row := range rows {
				if "media/"+row.StorageKey == file.path {
					id := row.ID
					manifest.Files = append(manifest.Files, manifestFile(file.path, file.data, &id))
					goto written
				}
			}
		}
		manifest.Files = append(manifest.Files, manifestFile(file.path, file.data, nil))
	written:
	}
	for _, file := range all {
		name := filepath.Join(dir, filepath.FromSlash(file.path))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, file.data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), rawManifest, 0o600); err != nil {
		t.Fatal(err)
	}
}

func manifestFile(path string, data []byte, id *uuid.UUID) exports.ManifestFile {
	sum := sha256.Sum256(data)
	return exports.ManifestFile{Path: path, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), MediaID: id}
}

func zipBundleDir(t *testing.T, dir string) string {
	t.Helper()
	outPath := filepath.Join(t.TempDir(), "bundle.zip")
	out, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return outPath
}

func validTestBundle(t *testing.T) (string, media.BundleMedia, []byte) {
	t.Helper()
	png := testPNG(t, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	id := uuid.New()
	key := "2026/01/" + id.String() + ".png"
	row := media.BundleMedia{
		ID: id, StorageKey: key, Filename: "image.png", MIME: "application/pdf",
		CreatedAt: time.Now().UTC(), URL: "/media/" + key,
	}
	dir := t.TempDir()
	entry := `{"type":"post","slug":"one","lang":"en","title":"One","body":[],"seo":{}}` + "\n"
	writeTestBundle(t, dir, entry, []media.BundleMedia{row}, []testBundleFile{{path: "media/" + key, data: png}}, nil)
	return dir, row, png
}

func TestVerifyBundleRefusesUnsafeOrChangedFiles(t *testing.T) {
	t.Run("file not in manifest", func(t *testing.T) {
		dir, _, _ := validTestBundle(t)
		if err := os.WriteFile(filepath.Join(dir, "media", "extra.png"), []byte("extra"), 0o600); err != nil {
			t.Fatal(err)
		}
		source, err := openBundleSource(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = source.Close() }()
		_, err = verifyBundle(source, 1<<20)
		if err == nil || !strings.Contains(err.Error(), "not in the manifest") {
			t.Fatalf("verify error = %v, want an unlisted media file refused", err)
		}
	})

	t.Run("sha mismatch", func(t *testing.T) {
		dir, row, _ := validTestBundle(t)
		path := filepath.Join(dir, "media", filepath.FromSlash(row.StorageKey))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data[len(data)-5] ^= 1
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		source, err := openBundleSource(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = source.Close() }()
		_, err = verifyBundle(source, 1<<20)
		if err == nil || !strings.Contains(err.Error(), "SHA-256") {
			t.Fatalf("verify error = %v, want a SHA-256 mismatch", err)
		}
	})

	t.Run("zip slip", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "evil.zip")
		out, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(out)
		if _, err := zw.Create("../evil"); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		_, err = openBundleSource(path)
		if err == nil || !strings.Contains(err.Error(), "not a safe relative path") {
			t.Fatalf("open error = %v, want zip slip refused", err)
		}
	})

	t.Run("directory symlink", func(t *testing.T) {
		dir, _, _ := validTestBundle(t)
		if err := os.Symlink(filepath.Join(dir, "entries.jsonl"), filepath.Join(dir, "linked.jsonl")); err != nil {
			t.Fatal(err)
		}
		_, err := openBundleSource(dir)
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("open error = %v, want symlink refused", err)
		}
	})

	t.Run("zip symlink", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "link.zip")
		out, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(out)
		header := &zip.FileHeader{Name: "linked", Method: zip.Store}
		header.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("entries.jsonl")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		_, err = openBundleSource(path)
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("open error = %v, want symlink refused", err)
		}
	})

	t.Run("unsafe storage key", func(t *testing.T) {
		png := testPNG(t, color.RGBA{R: 1, A: 255})
		row := media.BundleMedia{ID: uuid.New(), StorageKey: "../secret.png", Filename: "secret.png", CreatedAt: time.Now().UTC()}
		dir := t.TempDir()
		writeTestBundle(t, dir, `{"type":"post","slug":"one","lang":"en","title":"One","body":[],"seo":{}}`+"\n", []media.BundleMedia{row}, []testBundleFile{{path: "media/secret.png", data: png}}, nil)
		source, err := openBundleSource(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = source.Close() }()
		_, err = verifyBundle(source, 1<<20)
		if err == nil || !strings.Contains(err.Error(), "not a safe relative path") {
			t.Fatalf("verify error = %v, want unsafe storage key refused", err)
		}
	})
}

type staticBundleSource struct{ members []bundleMember }

func (s staticBundleSource) Members() []bundleMember { return s.members }
func (s staticBundleSource) Open(string) (io.ReadCloser, error) {
	return nil, errors.New("unexpected read")
}
func (s staticBundleSource) Close() error { return nil }

func TestVerifyBundleLimits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		members []bundleMember
		want    string
	}{
		{"file count", append([]bundleMember{{Path: "manifest.json"}}, make([]bundleMember, maxBundleFiles+1)...), "over the limit"},
		{"uncompressed size", []bundleMember{{Path: "media/2026/01/a.png", Size: maxBundleBytes + 1}}, "uncompresses"},
		{"manifest size", []bundleMember{{Path: "manifest.json", Size: 4<<20 + 1}}, "over the limit"},
		{"media list size", []bundleMember{{Path: "media.jsonl", Size: 64<<20 + 1}}, "over the limit"},
		{"entries size", []bundleMember{{Path: "entries.jsonl", Size: 256<<20 + 1}}, "over the limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := verifyBundle(staticBundleSource{members: tc.members}, 1<<20)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("verify error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestVerifyBundleTakesTheManifestOfTheMostFiles(t *testing.T) {
	id := uuid.New()
	file := manifestFile("media/2026/01/"+uuid.NewString()+"/"+id.String()+".webp", []byte("x"), &id)
	file.Size = 1 << 30
	raw, err := json.MarshalIndent(exports.Manifest{Files: slices.Repeat([]exports.ManifestFile{file}, maxBundleFiles)}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if limit := maxBundleTextBytes["manifest.json"]; int64(len(raw)) > limit {
		t.Errorf("a manifest of %d files takes %d bytes, over the limit of %d", maxBundleFiles, len(raw), limit)
	}
}

func TestParseBundleMediaLimitsTranslations(t *testing.T) {
	row := func(texts int) io.Reader {
		return strings.NewReader(`{"filename":"a.png","translations":[` + strings.TrimSuffix(strings.Repeat(`{"lang":"de","alt":"Bild"},`, texts), ",") + "]}\n")
	}
	rows, err := parseBundleMedia(row(200))
	if err != nil || len(rows) != 1 || len(rows[0].Texts) != 200 || rows[0].Texts[199].Alt != "Bild" {
		t.Errorf("200 translations = %d rows, %v, want them all", len(rows), err)
	}
	if _, err := parseBundleMedia(row(201)); err == nil || !strings.Contains(err.Error(), "line 1") || !strings.Contains(err.Error(), "at most 200 translations") {
		t.Errorf("201 translations = %v, want them refused with their line", err)
	}
	for texts, refused := range map[string]bool{`null`: false, `[]`: false, `{}`: true, `[{"language":"de"}]`: true} {
		if _, err := parseBundleMedia(strings.NewReader(`{"translations":` + texts + "}\n")); (err != nil) != refused {
			t.Errorf("translations %s = %v, want refused = %v", texts, err, refused)
		}
	}
}

func TestVerifyBundleUsesFileBytesNotDeclaredMIME(t *testing.T) {
	dir, row, _ := validTestBundle(t)
	source, err := openBundleSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()
	verified, err := verifyBundle(source, 1<<20)
	if err != nil {
		t.Fatalf("verify bundle: %v", err)
	}
	if len(verified.media) != 1 || verified.media[0].item.Upload.MIME != "image/png" {
		t.Fatalf("verified media MIME = %+v, want image/png from the bytes", verified.media)
	}
	if verified.media[0].item.ID != row.ID {
		t.Fatalf("verified media id = %s, want %s", verified.media[0].item.ID, row.ID)
	}
}

func TestVerifyBundleRefusesAnIconThatBreaksTheSizeRule(t *testing.T) {
	id := uuid.New()
	key := "2026/01/" + id.String() + ".png"
	row := media.BundleMedia{ID: id, StorageKey: key, Filename: "icon.png", CreatedAt: time.Now().UTC()}
	dir := t.TempDir()
	writeTestBundle(t, dir, `{"type":"post","slug":"one","lang":"en","title":"One","body":[],"seo":{}}`+"\n",
		[]media.BundleMedia{row}, []testBundleFile{{path: "media/" + key, data: testPNG(t, color.RGBA{R: 1, A: 255})}}, nil,
		testBundleSettings{siteIcon: &id})
	source, err := openBundleSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()
	if _, err := verifyBundle(source, 1<<20); err == nil || !strings.Contains(err.Error(), "not a square PNG of at least 512 pixels") {
		t.Fatalf("verify error = %v, want the site icon rule", err)
	}
}

// The front door tags cached images with the id in the file name, and the
// cleanup job deletes what no pending row owns under pending/.
func TestVerifyBundleRefusesAStorageKeySillWouldNotMake(t *testing.T) {
	id := uuid.New()
	name := id.String() + ".png"
	for _, tc := range []struct {
		key string
		ok  bool
	}{
		{"2026/01/" + name, true},
		{"2026/01/" + uuid.NewString() + "/" + name, true},
		{"2026/01/" + uuid.NewString() + ".png", false},
		{"pending/2026/01/" + name, false},
		{"Pending/2026/01/" + name, false},
		{"2026/01/.htaccess", false},
		{"2026/01/.hidden/" + name, false},
		{"2026/01/" + id.String() + ".html", false},
		{"2026/01/x" + name, false},
		{"2026/13/" + name, false},
		{name, false},
	} {
		t.Run(tc.key, func(t *testing.T) {
			row := media.BundleMedia{ID: id, StorageKey: tc.key, Filename: "image.png", CreatedAt: time.Now().UTC()}
			dir := t.TempDir()
			writeTestBundle(t, dir, `{"type":"post","slug":"one","lang":"en","title":"One","body":[],"seo":{}}`+"\n",
				[]media.BundleMedia{row}, []testBundleFile{{path: "media/" + tc.key, data: testPNG(t, color.RGBA{R: 1, A: 255})}}, nil)
			source, err := openBundleSource(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = source.Close() }()
			_, err = verifyBundle(source, 1<<20)
			if tc.ok && err != nil {
				t.Errorf("verify error = %v, want the key accepted", err)
			}
			if !tc.ok && (err == nil || !strings.Contains(err.Error(), "storage key does not name this file")) {
				t.Errorf("verify error = %v, want the key refused", err)
			}
		})
	}
}

type collisionFixture struct {
	bundle           string
	coverID          uuid.UUID
	coverKey         string
	coverBytes       []byte
	posterID         uuid.UUID
	posterKey        string
	posterBytes      []byte
	posterTargetID   uuid.UUID
	existingCoverKey string
}

func writeCollisionBundle(t *testing.T, withSettings ...bool) collisionFixture {
	t.Helper()
	coverBytes := testPNG(t, color.RGBA{R: 120, A: 255})
	posterBytes := testPNGSize(t, color.RGBA{B: 120, A: 255}, 512, 512)
	coverID, posterID := uuid.New(), uuid.New()
	f := collisionFixture{
		coverID:          coverID,
		coverKey:         "2026/01/" + coverID.String() + ".png",
		coverBytes:       coverBytes,
		posterID:         posterID,
		posterKey:        "2026/01/" + uuid.NewString() + "/" + posterID.String() + ".png",
		posterBytes:      posterBytes,
		posterTargetID:   uuid.New(),
		existingCoverKey: "existing/cover.png",
	}
	now := time.Now().UTC()
	rows := []media.BundleMedia{
		{ID: f.coverID, StorageKey: f.coverKey, Filename: "cover.png", MIME: "image/png", CreatedAt: now, Alt: "Cover", Caption: "Cover caption"},
		{ID: f.posterID, StorageKey: f.posterKey, Filename: "poster.png", MIME: "image/png", CreatedAt: now, Alt: "Poster", Caption: "Poster caption"},
	}
	mediaURL := func(key string) string { return "/media/" + key }
	image := func(key, alt string) string {
		return `{"src":"` + mediaURL(key) + `","alt":"` + alt + `","width":3,"height":2}`
	}
	card := func(key, title, site string) string {
		return `{"title":"` + title + `","text":"Card text","image":` + image(key, title+" image") + `,"href":"` + site + mediaURL(f.coverKey) + `"}`
	}
	body := `[
		{"_type":"image","src":"` + mediaURL(f.coverKey) + `","alt":"Embedded","width":3,"height":2},
		{"_type":"sectionHero","heading":"Welcome","image":` + image(f.coverKey, "Hero") + `},
		{"_type":"sectionCards","cards":[` + card(f.coverKey, "One", "https://partner.example") + `,` + card(f.posterKey, "Two", "https://source.example") + `]},
		{"_type":"sectionLogos","logos":[{"src":"` + mediaURL(f.coverKey) + `","alt":"Logo","width":3,"height":2}]}
	]`
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(body)); err != nil {
		t.Fatal(err)
	}
	entry := `{"type":"event","slug":"launch","lang":"en","title":"Launch","body":` + compact.String() +
		`,"seo":{"og_image":"` + mediaURL(f.coverKey) + `"},"cover_media_id":"` + f.coverID.String() +
		`","fields":{"poster":"` + f.posterID.String() + `"}}` + "\n"
	dir := t.TempDir()
	settings := []testBundleSettings{}
	if len(withSettings) != 0 && withSettings[0] {
		settings = append(settings, testBundleSettings{shareImage: &coverID, siteIcon: &posterID})
	}
	writeTestBundle(t, dir, entry, rows, []testBundleFile{
		{path: "media/" + f.coverKey, data: coverBytes},
		{path: "media/" + f.posterKey, data: posterBytes},
	}, nil, settings...)
	f.bundle = zipBundleDir(t, dir)
	return f
}

func useEventMediaModel(t *testing.T) {
	t.Helper()
	m := eventModel(t, model.Media("poster"))
	declared := content.DeclaredModel
	content.DeclaredModel = func() *model.Model { return m }
	t.Cleanup(func() { content.DeclaredModel = declared })
}

func insertCollisionMedia(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, id uuid.UUID, key string, data []byte) {
	t.Helper()
	upload, err := media.PrepareUpload(bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Put(t.Context(), key, bytes.NewReader(upload.Data), upload.Size, upload.MIME); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,width,height,alt,caption,sha256,status)
		VALUES ($1,$2,'existing.png',$3,$4,$5,$6,'Existing','',$7,'live')`,
		id, key, upload.MIME, upload.Size, upload.Width, upload.Height, upload.SHA256); err != nil {
		t.Fatal(err)
	}
}

func importBundleForTest(t *testing.T, bundle string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run([]string{"entries", "import", "--bundle", bundle}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestEntriesImportBundleReusesSameContentAndRewritesReferences(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	useEventMediaModel(t)
	fixture := writeCollisionBundle(t, true)
	targetDir := t.TempDir()
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", targetDir)
	driver, err := storage.NewLocal(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	insertCollisionMedia(t, pool, driver, fixture.coverID, fixture.existingCoverKey, fixture.coverBytes)
	insertCollisionMedia(t, pool, driver, fixture.posterTargetID, fixture.posterKey, fixture.posterBytes)

	code, stdout, stderr := importBundleForTest(t, fixture.bundle)
	if code != 0 {
		t.Fatalf("bundle import code = %d, stderr %q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "imported 1 entries and 0 media files" {
		t.Fatalf("bundle import stdout = %q", stdout)
	}
	var mediaRows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media`).Scan(&mediaRows); err != nil {
		t.Fatal(err)
	}
	if mediaRows != 2 {
		t.Errorf("media rows = %d, want the existing 2 reused", mediaRows)
	}
	var cover *uuid.UUID
	var body, seo, fields json.RawMessage
	if err := pool.QueryRow(t.Context(), `SELECT cover_media_id,body,seo,fields FROM entries WHERE type='event' AND lang='en' AND slug='launch'`).
		Scan(&cover, &body, &seo, &fields); err != nil {
		t.Fatal(err)
	}
	if cover == nil || *cover != fixture.coverID {
		t.Errorf("cover = %v, want reused media id %s", cover, fixture.coverID)
	}
	var fieldValues map[string]string
	if err := json.Unmarshal(fields, &fieldValues); err != nil {
		t.Fatal(err)
	}
	if fieldValues["poster"] != fixture.posterTargetID.String() {
		t.Errorf("poster field = %q, want rewritten target id %s", fieldValues["poster"], fixture.posterTargetID)
	}
	var shareImage, siteIcon *uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT seo_share_image_id, site_icon_id FROM site_settings`).Scan(&shareImage, &siteIcon); err != nil {
		t.Fatal(err)
	}
	if shareImage == nil || *shareImage != fixture.coverID || siteIcon == nil || *siteIcon != fixture.posterTargetID {
		t.Errorf("media settings = %v, %v; want %s, %s", shareImage, siteIcon, fixture.coverID, fixture.posterTargetID)
	}
	text := string(body) + string(seo)
	partner := "https://partner.example/media/" + fixture.coverKey
	if !strings.Contains(text, partner) {
		t.Errorf("body lost the link to another site's file %s: %s", partner, body)
	}
	text = strings.ReplaceAll(text, partner, "")
	if strings.Contains(text, fixture.coverKey) {
		t.Errorf("body or SEO still references source cover key %s: body %s seo %s", fixture.coverKey, body, seo)
	}
	for _, want := range []string{"/media/" + fixture.existingCoverKey, "/media/" + fixture.posterKey} {
		if !strings.Contains(text, want) {
			t.Errorf("body or SEO lacks %s: body %s seo %s", want, body, seo)
		}
	}
	if _, err := os.Stat(filepath.Join(targetDir, filepath.FromSlash(fixture.coverKey))); !os.IsNotExist(err) {
		t.Errorf("source cover key was written although the existing key was reused: stat error %v", err)
	}

	firstEntries, firstMedia := countEntriesAndMedia(t, pool)
	code, stdout, stderr = importBundleForTest(t, fixture.bundle)
	if code != 0 {
		t.Fatalf("second bundle import code = %d, stderr %q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "imported 0 entries and 0 media files" {
		t.Errorf("second bundle import stdout = %q", stdout)
	}
	entries, mediaRows := countEntriesAndMedia(t, pool)
	if entries != firstEntries || mediaRows != firstMedia {
		t.Errorf("second import counts entries/media = %d/%d, want unchanged %d/%d", entries, mediaRows, firstEntries, firstMedia)
	}
}

func TestEntriesImportBundleRechecksReusedMediaInItsWriteTransaction(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *media.Store, collisionFixture, *auth.User) error
	}{
		{"deleted", func(t *testing.T, store *media.Store, fixture collisionFixture, admin *auth.User) error {
			_, err := store.Delete(context.Background(), fixture.posterTargetID, admin)
			return err
		}},
		{"replaced", func(t *testing.T, store *media.Store, fixture collisionFixture, admin *auth.User) error {
			other := testPNG(t, color.RGBA{R: 4, G: 3, B: 2, A: 255})
			was, err := store.StoredFile(context.Background(), fixture.posterTargetID)
			if err != nil {
				return err
			}
			_, err = store.Replace(context.Background(), fixture.posterTargetID, was, bytes.NewReader(other), 1<<20, admin)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, driver := bundleTarget(t)
			useEventMediaModel(t)
			fixture := writeCollisionBundle(t)
			insertCollisionMedia(t, pool, driver, fixture.coverID, fixture.existingCoverKey, fixture.coverBytes)
			insertCollisionMedia(t, pool, driver, fixture.posterTargetID, fixture.posterKey, fixture.posterBytes)
			verified := verifyTestBundle(t, fixture.bundle)
			jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
			if err != nil {
				t.Fatal(err)
			}
			notifier := deploy.NotifierFunc(deploy.RecordTagsTx)
			changing := media.NewStore(pool, driver, notifier, jobs)
			admin := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
			hooked := &openHook{Creator: driver, key: fixture.posterKey, afterClose: func() {
				if err := tc.change(t, changing, fixture, admin); err != nil {
					t.Errorf("change the reused media after its check: %v", err)
				}
			}}

			err = importVerifiedForTest(t, pool, verified, hooked)
			if err == nil || !strings.Contains(err.Error(), "changed or was deleted") {
				t.Errorf("import error = %v, want the reused media change refused", err)
			}
			if entries, _ := countEntriesAndMedia(t, pool); entries != 0 {
				t.Errorf("refused import left %d entries, want none", entries)
			}
		})
	}
}

func countEntriesAndMedia(t *testing.T, pool *pgxpool.Pool) (int, int) {
	t.Helper()
	var entries, mediaRows int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM entries), (SELECT count(*) FROM media)`).Scan(&entries, &mediaRows); err != nil {
		t.Fatal(err)
	}
	return entries, mediaRows
}

func TestEntriesImportBundleStopsOnDifferentContentAtIDOrKey(t *testing.T) {
	for _, tc := range []struct {
		name   string
		byID   bool
		want   string
		target func(fixture collisionFixture) (uuid.UUID, string)
	}{
		{"same id different bytes", true, "different content", func(f collisionFixture) (uuid.UUID, string) {
			return f.coverID, "other/cover.png"
		}},
		{"same key different bytes", false, "different content", func(f collisionFixture) (uuid.UUID, string) {
			return uuid.New(), f.coverKey
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
			useEventMediaModel(t)
			fixture := writeCollisionBundle(t)
			targetDir := t.TempDir()
			t.Setenv("MEDIA_DRIVER", "local")
			t.Setenv("MEDIA_DIR", targetDir)
			driver, err := storage.NewLocal(targetDir)
			if err != nil {
				t.Fatal(err)
			}
			other := testPNG(t, color.RGBA{R: 1, G: 200, B: 1, A: 255})
			id, key := tc.target(fixture)
			insertCollisionMedia(t, pool, driver, id, key, other)

			code, _, stderr := importBundleForTest(t, fixture.bundle)
			if code == 0 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("bundle import code = %d stderr %q, want failure naming different content", code, stderr)
			}
			entries, mediaRows := countEntriesAndMedia(t, pool)
			if entries != 0 || mediaRows != 1 {
				t.Errorf("after refused import entries/media = %d/%d, want 0 entries and only the existing media row", entries, mediaRows)
			}
			r, err := driver.Open(t.Context(), key)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(r)
			_ = r.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, other) {
				t.Error("the existing object changed although the import was refused")
			}
		})
	}
}

func TestEntriesImportBundleRefusesUnconfiguredLanguage(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	useEventMediaModel(t)
	fixture := writeCollisionBundle(t)
	targetDir := t.TempDir()
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", targetDir)

	// zz passes the file's own dry run but is not a configured language. The
	// target check refuses the bundle before a media object or row is written.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "media", "2026", "01"), 0o755); err != nil {
		t.Fatal(err)
	}
	source, err := zip.OpenReader(fixture.bundle)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()
	for _, file := range source.File {
		if file.Name == "entries.jsonl" {
			r, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(r)
			_ = r.Close()
			if err != nil {
				t.Fatal(err)
			}
			data = bytes.Replace(data, []byte(`"lang":"en"`), []byte(`"lang":"zz"`), 1)
			writeCollisionEntryBundle(t, dir, string(data), fixture)
			break
		}
	}

	code, _, stderr := importBundleForTest(t, dir)
	if code == 0 || !strings.Contains(stderr, "language \"zz\" is not configured") {
		t.Fatalf("bundle import code = %d stderr %q, want the unconfigured language named", code, stderr)
	}
	entries, mediaRows := countEntriesAndMedia(t, pool)
	if entries != 0 || mediaRows != 0 {
		t.Errorf("failed import left entries/media = %d/%d, want none", entries, mediaRows)
	}
	for _, key := range []string{fixture.coverKey, fixture.posterKey} {
		if _, err := os.Stat(filepath.Join(targetDir, filepath.FromSlash(key))); !os.IsNotExist(err) {
			t.Errorf("failed import left stored object %s: stat error %v", key, err)
		}
	}
}

func writeCollisionEntryBundle(t *testing.T, dir, entries string, fixture collisionFixture) {
	t.Helper()
	now := time.Now().UTC()
	rows := []media.BundleMedia{
		{ID: fixture.coverID, StorageKey: fixture.coverKey, Filename: "cover.png", CreatedAt: now},
		{ID: fixture.posterID, StorageKey: fixture.posterKey, Filename: "poster.png", CreatedAt: now},
	}
	writeTestBundle(t, dir, entries, rows, []testBundleFile{
		{path: "media/" + fixture.coverKey, data: fixture.coverBytes},
		{path: "media/" + fixture.posterKey, data: fixture.posterBytes},
	}, nil)
}

func TestVerifyBundleRefusesSizeMismatchOversizeAndURLUnsafeKey(t *testing.T) {
	t.Run("size mismatch", func(t *testing.T) {
		dir, row, _ := validTestBundle(t)
		path := filepath.Join(dir, "media", filepath.FromSlash(row.StorageKey))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(data, 0), 0o600); err != nil {
			t.Fatal(err)
		}
		source, err := openBundleSource(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = source.Close() }()
		_, err = verifyBundle(source, 1<<20)
		if err == nil || !strings.Contains(err.Error(), "manifest says") {
			t.Fatalf("verify error = %v, want the manifest size mismatch", err)
		}
	})

	t.Run("upload size limit", func(t *testing.T) {
		dir, _, png := validTestBundle(t)
		source, err := openBundleSource(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = source.Close() }()
		_, err = verifyBundle(source, int64(len(png)-1))
		if err == nil || !strings.Contains(err.Error(), "file is too large") {
			t.Fatalf("verify error = %v, want the upload size limit", err)
		}
	})

	t.Run("encoded path character in storage key", func(t *testing.T) {
		png := testPNG(t, color.RGBA{R: 1, A: 255})
		row := media.BundleMedia{ID: uuid.New(), StorageKey: "2026/01/%2e%2e/secret.png", Filename: "secret.png", CreatedAt: time.Now().UTC()}
		dir := t.TempDir()
		writeTestBundle(t, dir, `{"type":"post","slug":"one","lang":"en","title":"One","body":[],"seo":{}}`+"\n",
			[]media.BundleMedia{row}, []testBundleFile{{path: "media/" + row.StorageKey, data: png}}, nil)
		source, err := openBundleSource(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = source.Close() }()
		_, err = verifyBundle(source, 1<<20)
		if err == nil || !strings.Contains(err.Error(), "not part of a JSON export bundle") {
			t.Fatalf("verify error = %v, want a URL-unsafe storage key refused", err)
		}
	})
}

func TestEntriesImportBundleDryRunWritesNothing(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	dir, _, _ := validTestBundle(t)
	targetDir := t.TempDir()
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", targetDir)

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "import", "--dry-run", "--bundle", dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("dry-run code = %d, stderr %q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "validated 1 entries and 1 media files" {
		t.Fatalf("dry-run stdout = %q", stdout.String())
	}
	entries, mediaRows := countEntriesAndMedia(t, pool)
	if entries != 0 || mediaRows != 0 {
		t.Errorf("dry-run wrote entries/media = %d/%d, want none", entries, mediaRows)
	}
	objects, err := filepath.Glob(filepath.Join(targetDir, "*", "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(objects) != 0 {
		t.Errorf("dry-run left objects %v", objects)
	}
}

func TestEntriesImportBundleRerunFollowsEntryReferences(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	ctx := t.Context()
	m := eventModel(t, model.Reference("parent", "event"))
	declared := content.DeclaredModel
	content.DeclaredModel = func() *model.Model { return m }
	t.Cleanup(func() { content.DeclaredModel = declared })

	sourceDriver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notifier := deploy.NotifierFunc(deploy.RecordTagsTx)
	contentStore := content.NewStore(pool, notifier).WithModel(m)
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	parent, err := contentStore.Create(ctx, content.Input{Type: "event", Slug: "parent", Lang: "en", Title: "Parent"}, author)
	if err != nil {
		t.Fatal(err)
	}
	child, err := contentStore.Create(ctx, content.Input{Type: "event", Slug: "child", Lang: "en", Title: "Child",
		Fields: json.RawMessage(`{"parent":"` + parent.ID.String() + `"}`)}, author)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []content.Entry{parent, child} {
		if _, err := contentStore.SetStatus(ctx, entry.ID, "published"); err != nil {
			t.Fatal(err)
		}
	}
	bundle := writeExportBundle(t, pool, contentStore, sourceDriver)

	testdb.Reset(t, pool)
	targetDir := t.TempDir()
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", targetDir)
	code, stdout, stderr := importBundleForTest(t, bundle)
	if code != 0 {
		t.Fatalf("bundle import code = %d, stderr %q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "imported 2 entries and 0 media files" {
		t.Fatalf("bundle import stdout = %q", stdout)
	}
	var targetParent uuid.UUID
	var fields json.RawMessage
	if err := pool.QueryRow(ctx, `SELECT p.id, c.fields FROM entries c JOIN entries p ON p.type='event' AND p.lang='en' AND p.slug='parent'
		WHERE c.type='event' AND c.lang='en' AND c.slug='child'`).Scan(&targetParent, &fields); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fields), targetParent.String()) {
		t.Fatalf("child fields = %s, want the target parent id %s", fields, targetParent)
	}
	if strings.Contains(string(fields), parent.ID.String()) && parent.ID != targetParent {
		t.Fatalf("child fields = %s still name the source parent id %s", fields, parent.ID)
	}

	code, stdout, stderr = importBundleForTest(t, bundle)
	if code != 0 {
		t.Fatalf("second bundle import code = %d, stderr %q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "imported 0 entries and 0 media files" {
		t.Errorf("second bundle import stdout = %q", stdout)
	}
}

func TestEntriesImportBundleRefusesPendingAndOrphanStorageCollisions(t *testing.T) {
	t.Run("pending upload", func(t *testing.T) {
		pool := testdb.Open(t)
		t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
		useEventMediaModel(t)
		fixture := writeCollisionBundle(t)
		targetDir := t.TempDir()
		t.Setenv("MEDIA_DRIVER", "local")
		t.Setenv("MEDIA_DIR", targetDir)
		driver, err := storage.NewLocal(targetDir)
		if err != nil {
			t.Fatal(err)
		}
		insertCollisionMedia(t, pool, driver, fixture.coverID, fixture.coverKey, fixture.coverBytes)
		if _, err := pool.Exec(t.Context(), `UPDATE media SET status='pending' WHERE id=$1`, fixture.coverID); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := importBundleForTest(t, fixture.bundle)
		if code == 0 || !strings.Contains(stderr, "pending upload") {
			t.Fatalf("bundle import code = %d stderr %q, want a pending upload collision", code, stderr)
		}
	})

	t.Run("orphan object with different bytes", func(t *testing.T) {
		pool := testdb.Open(t)
		t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
		useEventMediaModel(t)
		fixture := writeCollisionBundle(t)
		targetDir := t.TempDir()
		t.Setenv("MEDIA_DRIVER", "local")
		t.Setenv("MEDIA_DIR", targetDir)
		driver, err := storage.NewLocal(targetDir)
		if err != nil {
			t.Fatal(err)
		}
		other := testPNG(t, color.RGBA{R: 9, G: 9, B: 9, A: 255})
		if err := driver.Put(t.Context(), fixture.coverKey, bytes.NewReader(other), int64(len(other)), "image/png"); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := importBundleForTest(t, fixture.bundle)
		if code == 0 || !strings.Contains(stderr, "already holds a different file") {
			t.Fatalf("bundle import code = %d stderr %q, want the storage collision named", code, stderr)
		}
		entries, mediaRows := countEntriesAndMedia(t, pool)
		if entries != 0 || mediaRows != 0 {
			t.Errorf("after refused import entries/media = %d/%d, want none", entries, mediaRows)
		}
	})
}

func TestEntriesImportBundleStopsWhenAnEntryDiffers(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	useEventMediaModel(t)
	fixture := writeCollisionBundle(t)
	targetDir := t.TempDir()
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", targetDir)

	code, _, stderr := importBundleForTest(t, fixture.bundle)
	if code != 0 {
		t.Fatalf("first bundle import code = %d, stderr %q", code, stderr)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET title='Changed' WHERE type='event' AND lang='en' AND slug='launch'`); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = importBundleForTest(t, fixture.bundle)
	if code == 0 || !strings.Contains(stderr, "already exists in the target with different content") {
		t.Fatalf("second bundle import code = %d stderr %q, want the entry conflict named", code, stderr)
	}
	var title string
	if err := pool.QueryRow(t.Context(), `SELECT title FROM entries WHERE type='event' AND lang='en' AND slug='launch'`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "Changed" {
		t.Errorf("entry title = %q, want the target row left unchanged", title)
	}
}

// putHook records the keys written to it and runs before ahead of the first
// write, between an import's plan and its storage writes.
type putHook struct {
	storage.Creator
	before func()
	puts   []string
}

func (d *putHook) PutNew(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if before := d.before; before != nil {
		d.before = nil
		before()
	}
	d.puts = append(d.puts, key)
	return d.Creator.PutNew(ctx, key, r, size, mime)
}

// everyPut calls before ahead of every file the import stores.
type everyPut struct {
	storage.Creator
	before func()
}

func (d *everyPut) PutNew(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	d.before()
	return d.Creator.PutNew(ctx, key, r, size, mime)
}

type deleteHook struct {
	storage.Creator
	keys []string
}

func (d *deleteHook) Delete(ctx context.Context, key string) error {
	d.keys = append(d.keys, key)
	return d.Creator.Delete(ctx, key)
}

func terminateBundleImportLock(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var ended bool
	if err := pool.QueryRow(t.Context(), `SELECT pg_terminate_backend(pid, 5000) FROM pg_locks
		WHERE locktype = 'advisory' AND granted AND objsubid = 1
			AND (classid::bigint << 32) | objid::bigint = $1
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`,
		bundleImportLockKey).Scan(&ended); err != nil || !ended {
		t.Fatalf("end the session that holds the lock: ended %v, error %v", ended, err)
	}
}

type openHook struct {
	storage.Creator
	key        string
	afterClose func()
	fired      bool
}

func (d *openHook) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	r, err := d.Creator.Open(ctx, key)
	if err != nil || d.fired || key != d.key {
		return r, err
	}
	d.fired = true
	return closeHook{ReadCloser: r, afterClose: d.afterClose}, nil
}

type closeHook struct {
	io.ReadCloser
	afterClose func()
}

func (r closeHook) Close() error {
	err := r.ReadCloser.Close()
	if r.afterClose != nil {
		r.afterClose()
	}
	return err
}

func verifyTestBundle(t *testing.T, bundle string) *verifiedBundle {
	t.Helper()
	source, err := openBundleSource(bundle)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	verified, err := verifyBundle(source, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return verified
}

func importVerifiedForTest(t *testing.T, pool *pgxpool.Pool, verified *verifiedBundle, driver storage.Creator) error {
	t.Helper()
	notifier := deploy.NotifierFunc(deploy.RecordTagsTx)
	return runVerifiedBundleImport(t.Context(), verified, pool, content.NewStore(pool, notifier),
		media.NewStore(pool, driver, notifier, nil), driver, notifier, io.Discard, io.Discard)
}

func bundleTarget(t *testing.T) (*pgxpool.Pool, storage.Creator) {
	t.Helper()
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	dir := t.TempDir()
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", dir)
	driver, err := storage.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return pool, driver
}

func hasObject(t *testing.T, driver storage.Driver, key string) bool {
	t.Helper()
	r, err := driver.Open(t.Context(), key)
	if errors.Is(err, storage.ErrNotFound) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	return true
}

func expectRerunWritesNothing(t *testing.T, bundle string) {
	t.Helper()
	code, stdout, stderr := importBundleForTest(t, bundle)
	if code != 0 || strings.TrimSpace(stdout) != "imported 0 entries and 0 media files" {
		t.Errorf("rerun of the same bundle: code %d, stdout %q, stderr %q; want nothing imported", code, stdout, stderr)
	}
}

func TestEntriesImportBundleKeepsTheFilesOfAConcurrentImport(t *testing.T) {
	pool, driver := bundleTarget(t)
	useEventMediaModel(t)
	fixture := writeCollisionBundle(t)
	verified := verifyTestBundle(t, fixture.bundle)

	var second error
	first := importVerifiedForTest(t, pool, verified, &putHook{Creator: driver, before: func() {
		second = importVerifiedForTest(t, pool, verified, driver)
	}})
	for _, key := range []string{fixture.coverKey, fixture.posterKey} {
		if !hasObject(t, driver, key) {
			t.Errorf("the media row of %s has no file after two imports at once", key)
		}
	}
	if first != nil || second == nil || !strings.Contains(second.Error(), "another bundle import is running") {
		t.Errorf("first import error %v, second %v; want the second refused while the first runs", first, second)
	}
	if entries, mediaRows := countEntriesAndMedia(t, pool); entries != 1 || mediaRows != 2 {
		t.Errorf("entries/media = %d/%d, want 1/2", entries, mediaRows)
	}
	expectRerunWritesNothing(t, fixture.bundle)
}

// The first import passes its lock check, loses the lock and is overtaken.
func TestEntriesImportBundleNeverReplacesTheFileOfAnotherImport(t *testing.T) {
	pool, driver := bundleTarget(t)
	firstDir, row, _ := validTestBundle(t)
	other := testPNG(t, color.RGBA{G: 200, A: 255})
	secondDir := t.TempDir()
	writeTestBundle(t, secondDir, `{"type":"post","slug":"one","lang":"en","title":"One","body":[],"seo":{}}`+"\n",
		[]media.BundleMedia{row}, []testBundleFile{{path: "media/" + row.StorageKey, data: other}}, nil)
	first, second := verifyTestBundle(t, firstDir), verifyTestBundle(t, secondDir)

	err := importVerifiedForTest(t, pool, first, &putHook{Creator: driver, before: func() {
		terminateBundleImportLock(t, pool)
		if err := importVerifiedForTest(t, pool, second, driver); err != nil {
			t.Errorf("second import: %v", err)
		}
	}})
	if !errors.Is(err, storage.ErrExists) {
		t.Errorf("first import error = %v, want the existing file kept", err)
	}
	if ok, err := storedObjectMatches(t.Context(), driver, row.StorageKey, second.media[0].item.Upload); err != nil || !ok {
		t.Errorf("the second import's file matches its media row = %v, %v, want true", ok, err)
	}
}

func TestReusedEntryMetTwiceIsAChangedEntry(t *testing.T) {
	pool, _ := bundleTarget(t)
	dir := t.TempDir()
	writeTestBundle(t, dir, `{"type":"post","slug":"one","lang":"en","title":"One","body":[],"seo":{}}`+"\n", nil, nil, nil)
	if code, _, stderr := importBundleForTest(t, dir); code != 0 {
		t.Fatalf("import code = %d, stderr %q", code, stderr)
	}
	var row existingBundleEntry
	if err := pool.QueryRow(t.Context(), `SELECT id, version FROM entries`).Scan(&row.id, &row.version); err != nil {
		t.Fatal(err)
	}
	before := row
	before.version--
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if err := checkReusedBundleEntriesTx(t.Context(), tx, []existingBundleEntry{row}); err != nil {
			t.Errorf("an entry that did not change: %v", err)
		}
		return checkReusedBundleEntriesTx(t.Context(), tx, []existingBundleEntry{before, row})
	})
	if err == nil || !strings.Contains(err.Error(), "changed or was deleted") {
		t.Errorf("an entry read at two addresses: error = %v, want it reported as changed", err)
	}
}

func TestEntriesImportBundleWaitsForAPendingFileDelete(t *testing.T) {
	pool, _ := bundleTarget(t)
	useEventMediaModel(t)
	fixture := writeCollisionBundle(t)
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Insert(t.Context(), media.PurgeDeletedArgs{ID: fixture.coverID, Key: fixture.coverKey}, nil); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := importBundleForTest(t, fixture.bundle)
	if code == 0 || !strings.Contains(stderr, "still being removed") {
		t.Fatalf("import code = %d, stderr %q; want a refusal, because the queued delete would remove the imported file", code, stderr)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'purge_deleted_media'`); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := importBundleForTest(t, fixture.bundle); code != 0 {
		t.Fatalf("import after the delete ran: code = %d, stderr %q", code, stderr)
	}
}

// The cleanup job of a media replace that failed can queue the delete of a file
// after the import planned. The delete may already have run when the import commits.
func TestEntriesImportBundleRefusesAFileDeletedWhileItRan(t *testing.T) {
	for _, tc := range []struct {
		name string
		runs bool
	}{{"the delete is queued", false}, {"the delete has run", true}} {
		t.Run(tc.name, func(t *testing.T) {
			pool, driver := bundleTarget(t)
			useEventMediaModel(t)
			fixture := writeCollisionBundle(t)
			jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
			if err != nil {
				t.Fatal(err)
			}
			purge := media.PurgeDeletedArgs{ID: fixture.coverID, Key: fixture.coverKey}
			finish := func() {
				t.Helper()
				worker := media.NewPurgeWorker(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx))
				if err := worker.Work(t.Context(), &river.Job[media.PurgeDeletedArgs]{Args: purge}); err != nil {
					t.Error(err)
				}
				if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'purge_deleted_media'`); err != nil {
					t.Error(err)
				}
			}
			// The delete of the file before the import is no reason to refuse it.
			if _, err := jobs.Insert(t.Context(), purge, nil); err != nil {
				t.Fatal(err)
			}
			finish()

			// The cover is stored before the poster.
			puts := 0
			hook := &everyPut{Creator: driver, before: func() {
				if puts++; puts != 2 {
					return
				}
				if !hasObject(t, driver, fixture.coverKey) {
					t.Error("the cover is not stored yet, so the test shows nothing")
				}
				if _, err := jobs.Insert(t.Context(), purge, nil); err != nil {
					t.Error(err)
				}
				if tc.runs {
					finish()
				}
			}}
			verified := verifyTestBundle(t, fixture.bundle)
			if err := importVerifiedForTest(t, pool, verified, hook); err == nil || !strings.Contains(err.Error(), "run the import again") {
				t.Errorf("import = %v, want it refused", err)
			}
			if entries, mediaRows := countEntriesAndMedia(t, pool); entries != 0 || mediaRows != 0 {
				t.Errorf("entries/media = %d/%d, want none, since the cover's file is there = %v", entries, mediaRows, hasObject(t, driver, fixture.coverKey))
			}
			if !tc.runs {
				finish()
			}
			if err := importVerifiedForTest(t, pool, verified, driver); err != nil {
				t.Errorf("import after the delete ran: %v", err)
			}
			if !hasObject(t, driver, fixture.coverKey) {
				t.Error("the cover's row has no file")
			}
		})
	}
}

// Deleting a file locks the entries that use it before the file.
func TestEntriesImportBundleLocksTranslationsBeforeReusedMedia(t *testing.T) {
	pool, driver := bundleTarget(t)
	_, row, png := validTestBundle(t)
	insertCollisionMedia(t, pool, driver, row.ID, row.StorageKey, png)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, name, url_prefix) VALUES ('de', 'Deutsch', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	source, err := content.NewStore(pool, &testdb.Notifier{}).Create(t.Context(), content.Input{Type: "post", Slug: "source", Lang: "en", Title: "Source"}, editor)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeTestBundle(t, dir, `{"type":"post","slug":"quelle","lang":"de","title":"Quelle","body":[],"seo":{},"translation_group":"`+source.TranslationGroup.String()+`"}`+"\n",
		[]media.BundleMedia{row}, []testBundleFile{{path: "media/" + row.StorageKey, data: png}}, nil)
	verified := verifyTestBundle(t, dir)
	testdb.LocksInOrder(t, pool, func() error { return importVerifiedForTest(t, pool, verified, driver) },
		`SELECT 1 FROM entries WHERE id = $1 FOR NO KEY UPDATE`, source.ID, `SELECT 1 FROM media WHERE id = $1 FOR UPDATE`, row.ID)
}

// brokenPut fails to store the file at key, with or without having stored it.
type brokenPut struct {
	storage.Creator
	key    string
	stores bool
	err    error
}

func (d brokenPut) PutNew(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if key != d.key {
		return d.Creator.PutNew(ctx, key, r, size, mime)
	}
	if d.stores {
		if err := d.Creator.PutNew(ctx, key, r, size, mime); err != nil {
			return err
		}
	}
	return d.err
}

func TestEntriesImportBundleNamesTheFilesItMayHaveStored(t *testing.T) {
	for name, tc := range map[string]struct {
		stores bool
		err    error
		named  bool
	}{
		"the answer is lost":     {true, errors.New("connection reset"), true},
		"another file was there": {false, storage.ErrExists, false},
	} {
		t.Run(name, func(t *testing.T) {
			pool, driver := bundleTarget(t)
			useEventMediaModel(t)
			fixture := writeCollisionBundle(t)
			verified := verifyTestBundle(t, fixture.bundle)
			var stderr bytes.Buffer
			notifier := deploy.NotifierFunc(deploy.RecordTagsTx)
			second := brokenPut{Creator: driver, key: fixture.posterKey, stores: tc.stores, err: tc.err}
			if err := runVerifiedBundleImport(t.Context(), verified, pool, content.NewStore(pool, notifier),
				media.NewStore(pool, driver, notifier, nil), second, notifier, io.Discard, &stderr); !errors.Is(err, tc.err) {
				t.Fatalf("import = %v, want %v", err, tc.err)
			}
			if !strings.Contains(stderr.String(), "/media/"+fixture.coverKey+"\n") {
				t.Errorf("message = %q, want it to name the stored file", stderr.String())
			}
			if got := strings.Contains(stderr.String(), "/media/"+fixture.posterKey+"\n"); got != tc.named {
				t.Errorf("message = %q, want the file whose write failed named = %v", stderr.String(), tc.named)
			}
		})
	}
}

// Deleting them could take a file from another import that already uses it.
func TestEntriesImportBundleKeepsItsFilesWhenEntriesFail(t *testing.T) {
	pool, driver := bundleTarget(t)
	fixtureDir, row, data := validTestBundle(t)
	entry := `{"type":"post","slug":"one","lang":"en","title":"One","status":"published","body":[],"seo":{}}` + "\n"
	keptID := uuid.New()
	kept := media.BundleMedia{ID: keptID, StorageKey: "2026/01/" + keptID.String() + ".png", Filename: "kept.png", CreatedAt: row.CreatedAt}
	keptData := testPNG(t, color.RGBA{G: 77, A: 255})
	writeTestBundle(t, fixtureDir, entry, []media.BundleMedia{kept, row}, []testBundleFile{
		{path: "media/" + kept.StorageKey, data: keptData}, {path: "media/" + row.StorageKey, data: data},
	}, nil)
	verified := verifyTestBundle(t, fixtureDir)
	upload, err := media.PrepareUpload(bytes.NewReader(keptData), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Put(t.Context(), kept.StorageKey, bytes.NewReader(upload.Data), upload.Size, upload.MIME); err != nil {
		t.Fatal(err)
	}
	// The site refuses the published entry only when the entries are written.
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, require_approval) VALUES (true, true)`); err != nil {
		t.Fatal(err)
	}

	hook := &putHook{Creator: driver}
	deletes := &deleteHook{Creator: hook}
	err = importVerifiedForTest(t, pool, verified, deletes)
	if err == nil || !strings.Contains(err.Error(), "requires approval") {
		t.Fatalf("import error = %v, want the published entry refused", err)
	}
	if !slices.Equal(hook.puts, []string{row.StorageKey}) {
		t.Fatalf("files written before the failure = %v, want only %s", hook.puts, row.StorageKey)
	}
	if len(deletes.keys) != 0 {
		t.Errorf("the failed import deleted %v, want every file kept", deletes.keys)
	}
	if entries, mediaRows := countEntriesAndMedia(t, pool); entries != 0 || mediaRows != 0 {
		t.Errorf("failed import left entries/media = %d/%d, want none", entries, mediaRows)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE site_settings SET require_approval = false`); err != nil {
		t.Fatal(err)
	}
	hook.puts = nil
	if err := importVerifiedForTest(t, pool, verified, hook); err != nil || len(hook.puts) != 0 {
		t.Errorf("second import = %v and wrote %v, want it to use the files that are there", err, hook.puts)
	}
}

func TestEntriesImportBundleKeepsItsFilesWhenTheCommitFails(t *testing.T) {
	pool, driver := bundleTarget(t)
	bundle, row, _ := validTestBundle(t)
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION test_failed_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'commit refused'; END $$;
		DROP TRIGGER IF EXISTS test_failed_commit ON media;
		CREATE CONSTRAINT TRIGGER test_failed_commit AFTER INSERT ON media DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW EXECUTE FUNCTION test_failed_commit()`); err != nil {
		t.Fatal(err)
	}
	drop := func() {
		if _, err := pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_failed_commit() CASCADE`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(drop)
	if code, _, stderr := importBundleForTest(t, bundle); code == 0 || !strings.Contains(stderr, "commit refused") {
		t.Fatalf("import code = %d, stderr %q; want the commit to fail", code, stderr)
	}
	if !hasObject(t, driver, row.StorageKey) {
		t.Error("the file is gone, although a failed commit can be one whose answer was lost")
	}
	drop()
	if code, stdout, stderr := importBundleForTest(t, bundle); code != 0 || strings.TrimSpace(stdout) != "imported 1 entries and 1 media files" {
		t.Errorf("second import: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// changingSource serves the files in later from their second read on, as a
// directory does when someone replaces a file while the import reads it.
type changingSource struct {
	bundleSource
	later map[string][]byte
	reads map[string]int
}

func (s *changingSource) Open(name string) (io.ReadCloser, error) {
	s.reads[name]++
	if data, ok := s.later[name]; ok && s.reads[name] > 1 {
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	return s.bundleSource.Open(name)
}

func TestVerifyBundleUsesTheBytesItChecked(t *testing.T) {
	dir, row, data := validTestBundle(t)
	source, err := openBundleSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()
	other := testPNG(t, color.RGBA{R: 200, A: 255})
	verified, err := verifyBundle(&changingSource{bundleSource: source, reads: map[string]int{}, later: map[string][]byte{
		"entries.jsonl":           []byte(`{"type":"post","slug":"one","lang":"en","title":"Replaced","body":[],"seo":{}}` + "\n"),
		"media.jsonl":             []byte(`{"id":"` + row.ID.String() + `","storage_key":"` + row.StorageKey + `","filename":"replaced.png","created_at":"2026-01-01T00:00:00Z"}` + "\n"),
		"media/" + row.StorageKey: other,
	}}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got := verified.entries[0].Input.Title; got != "One" {
		t.Errorf("entry title = %q, want the one whose hash was checked", got)
	}
	if got := verified.media[0].item.Filename; got != row.Filename {
		t.Errorf("media filename = %q, want the one whose hash was checked", got)
	}
	want, err := media.PrepareUpload(bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got := verified.media[0].item.Upload.SHA256; got != want.SHA256 {
		t.Errorf("media sha256 = %s, want %s from the bytes whose hash was checked", got, want.SHA256)
	}
}

func TestEntriesImportBundleRefusesAMediaFileReplacedAfterTheCheck(t *testing.T) {
	pool, driver := bundleTarget(t)
	dir, row, data := validTestBundle(t)
	verified := verifyTestBundle(t, dir)
	other := testPNG(t, color.RGBA{R: 3, G: 2, B: 1, A: 255})
	if len(other) != len(data) {
		t.Fatalf("replacement is %d bytes, want %d so that only the hash tells them apart", len(other), len(data))
	}
	if err := os.WriteFile(filepath.Join(dir, "media", filepath.FromSlash(row.StorageKey)), other, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := importVerifiedForTest(t, pool, verified, driver); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("import error = %v, want the replaced file refused", err)
	}
	entries, mediaRows := countEntriesAndMedia(t, pool)
	if entries != 0 || mediaRows != 0 || hasObject(t, driver, row.StorageKey) {
		t.Errorf("refused import left entries/media = %d/%d and file %v, want nothing", entries, mediaRows, hasObject(t, driver, row.StorageKey))
	}
}

func TestEntriesImportBundleRerunAllowsLinksTheFirstImportLeftOut(t *testing.T) {
	bundleTarget(t)
	m := eventModel(t, model.Reference("parent", "event"), model.Media("poster"))
	declared := content.DeclaredModel
	content.DeclaredModel = func() *model.Model { return m }
	t.Cleanup(func() { content.DeclaredModel = declared })

	parent := uuid.NewString()
	child := `{"id":"` + uuid.NewString() + `","type":"event","slug":"child","lang":"en","title":"Child","body":[],"seo":{},"cover_media_id":"` +
		uuid.NewString() + `","fields":{"parent":"` + parent + `","poster":"` + uuid.NewString() + `"}}` + "\n"
	dir := t.TempDir()
	writeTestBundle(t, dir, child, nil, nil, nil)
	code, _, stderr := importBundleForTest(t, dir)
	if code != 0 || !strings.Contains(stderr, "fields.parent") || !strings.Contains(stderr, "fields.poster") || !strings.Contains(stderr, "without their cover") {
		t.Fatalf("import code = %d, stderr %q; want the cover and both links left out with a warning", code, stderr)
	}
	expectRerunWritesNothing(t, dir)

	// With the parent in the bundle the child has a link that the stored entry
	// lacks.
	withParent := t.TempDir()
	writeTestBundle(t, withParent, `{"id":"`+parent+`","type":"event","slug":"parent","lang":"en","title":"Parent","body":[],"seo":{}}`+"\n"+child, nil, nil, nil)
	code, _, stderr = importBundleForTest(t, withParent)
	if code == 0 || !strings.Contains(stderr, "event/en/child already exists in the target with different content") {
		t.Errorf("import with the parent: code = %d, stderr %q; want the child's missing link reported", code, stderr)
	}
}

// The plan is made before the files are stored, and the site stays in use.
func TestEntriesImportBundleRefusesASiteThatChangedWhileItStoredFiles(t *testing.T) {
	m := eventModel(t, model.Reference("parent", "event"))
	declared := content.DeclaredModel
	content.DeclaredModel = func() *model.Model { return m }
	t.Cleanup(func() { content.DeclaredModel = declared })

	for _, tc := range []struct{ name, change, want string }{
		{"the parent of a new entry is deleted", `DELETE FROM entries WHERE slug = 'parent'`, "changed or was deleted in the target site"},
		{"the parent moves to another address", `UPDATE entries SET slug = 'moved', version = version + 1 WHERE slug = 'parent'`, "changed or was deleted in the target site"},
		{"the default language changes", "", `the bundle's default language is "en" and this site's is "de"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, driver := bundleTarget(t)
			parentID := uuid.NewString()
			parent := `{"id":"` + parentID + `","type":"event","slug":"parent","lang":"en","title":"Parent","body":[],"seo":{}}` + "\n"
			child := `{"id":"` + uuid.NewString() + `","type":"event","slug":"child","lang":"en","title":"Child","body":[],"seo":{},"fields":{"parent":"` + parentID + `"}}` + "\n"
			first := t.TempDir()
			writeTestBundle(t, first, parent, nil, nil, nil)
			if code, _, stderr := importBundleForTest(t, first); code != 0 {
				t.Fatalf("import the parent: code = %d, stderr %q", code, stderr)
			}
			dir, row, data := validTestBundle(t)
			row.Alt = "A red square"
			writeTestBundle(t, dir, parent+child, []media.BundleMedia{row}, []testBundleFile{{path: "media/" + row.StorageKey, data: data}}, nil)

			hook := &putHook{Creator: driver, before: func() {
				if tc.change == "" {
					setDefaultLanguage(t, pool, "de")
					return
				}
				if tag, err := pool.Exec(t.Context(), tc.change); err != nil || tag.RowsAffected() != 1 {
					t.Errorf("change the site: %d rows, %v", tag.RowsAffected(), err)
				}
			}}
			t.Cleanup(func() { setDefaultLanguage(t, pool, "en") })
			err := importVerifiedForTest(t, pool, verifyTestBundle(t, dir), hook)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("import error = %v, want %q", err, tc.want)
			}
			var added int
			if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM entries WHERE slug = 'child') + (SELECT count(*) FROM media)`).Scan(&added); err != nil {
				t.Fatal(err)
			}
			if added != 0 {
				t.Errorf("the refused import added %d entries and media items, want none", added)
			}
		})
	}
}

func setDefaultLanguage(t *testing.T, pool *pgxpool.Pool, lang string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{false, true} {
		if _, err := pool.Exec(context.Background(), `UPDATE languages SET is_default = $2 WHERE (code = $1) = $2`, lang, on); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEntriesImportBundleComparesNumbersExactly(t *testing.T) {
	pool, _ := bundleTarget(t)
	dir := t.TempDir()
	writeTestBundle(t, dir, `{"type":"post","slug":"one","lang":"en","title":"One","seo":{},"body":[`+
		`{"_type":"block","children":[{"_type":"span","text":"x"}],"ref":9007199254740993,"ratio":1.50,"size":1e3}]}`+"\n", nil, nil, nil)
	if code, _, stderr := importBundleForTest(t, dir); code != 0 {
		t.Fatalf("import code = %d, stderr %q", code, stderr)
	}
	expectRerunWritesNothing(t, dir)
	tag, err := pool.Exec(t.Context(), `UPDATE entries SET body = replace(body::text, '9007199254740993', '9007199254740992')::jsonb WHERE body::text LIKE '%9007199254740993%'`)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("change the stored number: %d rows, %v", tag.RowsAffected(), err)
	}
	code, stdout, stderr := importBundleForTest(t, dir)
	if code == 0 || !strings.Contains(stderr, "different content") {
		t.Errorf("import over 9007199254740992 instead of 9007199254740993: code = %d, stdout %q, stderr %q; want a conflict", code, stdout, stderr)
	}
}

func TestEntriesImportBundleRefusesMediaTextInAnotherDefaultLanguage(t *testing.T) {
	pool, _ := bundleTarget(t)
	entry := `{"type":"post","slug":"one","lang":"en","title":"One","body":[],"seo":{}}` + "\n"
	bundle := func(alt string) string {
		dir, row, data := validTestBundle(t)
		row.Alt = alt
		writeTestBundle(t, dir, entry, []media.BundleMedia{row}, []testBundleFile{{path: "media/" + row.StorageKey, data: data}}, nil)
		return dir
	}
	withoutLanguage := bundle("A red square")
	path := filepath.Join(withoutLanguage, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(raw, []byte(`"default_lang":"en",`), nil, 1), 0o600); err != nil {
		t.Fatal(err)
	}
	setDefaultLanguage(t, pool, "de")
	t.Cleanup(func() { setDefaultLanguage(t, pool, "en") })

	for _, tc := range []struct{ name, bundle, want string }{
		{"English text on a German site", bundle("A red square"), `the bundle's default language is "en" and this site's is "de"`},
		{"text in an unnamed language", withoutLanguage, "does not name the language"},
	} {
		code, _, stderr := importBundleForTest(t, tc.bundle)
		if code == 0 || !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: code = %d, stderr %q; want %q", tc.name, code, stderr, tc.want)
		}
	}
	if entries, mediaRows := countEntriesAndMedia(t, pool); entries != 0 || mediaRows != 0 {
		t.Fatalf("refused imports left entries/media = %d/%d, want none", entries, mediaRows)
	}
	withoutText := bundle("")
	if code, _, stderr := importBundleForTest(t, withoutText); code != 0 {
		t.Fatalf("media without text: code = %d, stderr %q; want it imported whatever the default language", code, stderr)
	}
	expectRerunWritesNothing(t, withoutText)
}

func TestEntriesImportBundleRunsOnASingleConnectionPool(t *testing.T) {
	pool, _ := bundleTarget(t)
	useEventMediaModel(t)
	fixture := writeCollisionBundle(t)
	verified := verifyTestBundle(t, fixture.bundle)
	single, err := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	query := single.Query()
	query.Set("pool_max_conns", "1")
	single.RawQuery = query.Encode()
	t.Setenv("DATABASE_URL", single.String())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	run := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		one, contentStore, mediaStore, driver, notifier, err := openBundleStores(ctx, cfg)
		if err != nil {
			return err
		}
		defer one.Close()
		return runVerifiedBundleImport(ctx, verified, one, contentStore, mediaStore, driver, notifier, io.Discard, io.Discard)
	}

	if err := run(); err != nil {
		t.Fatalf("import on a pool of one connection: %v", err)
	}
	if entries, mediaRows := countEntriesAndMedia(t, pool); entries != 1 || mediaRows != 2 {
		t.Errorf("entries/media = %d/%d, want 1/2", entries, mediaRows)
	}
	// A rerun against a changed entry also reads which links it left out.
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET title = 'Changed'`); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "already exists in the target with different content") {
		t.Errorf("rerun against a changed entry: %v", err)
	}
}

func TestEntriesImportBundleStopsWhenItLosesItsLock(t *testing.T) {
	pool, driver := bundleTarget(t)
	useEventMediaModel(t)
	verified := verifyTestBundle(t, writeCollisionBundle(t).bundle)
	hook := &putHook{Creator: driver, before: func() { terminateBundleImportLock(t, pool) }}

	if err := importVerifiedForTest(t, pool, verified, hook); err == nil {
		t.Error("the import reported success although it lost its lock")
	}
	if len(hook.puts) != 1 {
		t.Errorf("files written = %v, want none after the one under way when the lock was lost", hook.puts)
	}
	if entries, mediaRows := countEntriesAndMedia(t, pool); entries != 0 || mediaRows != 0 {
		t.Errorf("entries/media = %d/%d, want 0/0", entries, mediaRows)
	}
}

func TestRewriteMediaReferenceMatchesTheExportingSiteByHostAndPort(t *testing.T) {
	keys := map[string]string{"a.png": "b.png", "same.png": "same.png"}
	for _, test := range []struct{ site, raw, want string }{
		{"https://source.example", "https://source.example/media/same.png", "/media/same.png"},
		{"https://source.example", "https://partner.example/media/same.png", "https://partner.example/media/same.png"},
		{"https://source.example", "/media/same.png", "/media/same.png"},
		{"https://source.example", "https://source.example:443/media/a.png", "/media/b.png"},
		{"https://source.example:443", "https://SOURCE.example/media/a.png", "/media/b.png"},
		{"http://source.example", "http://source.example:80/media/a.png", "/media/b.png"},
		{"http://localhost:8081", "http://localhost:8081/media/a.png", "/media/b.png"},
		{"http://localhost:8081", "http://localhost:9000/media/a.png", "http://localhost:9000/media/a.png"},
		{"https://source.example", "https://source.example:8443/media/a.png", "https://source.example:8443/media/a.png"},
		{"https://source.example", "http://source.example/media/a.png", "http://source.example/media/a.png"},
		{"https://source.example", "https://partner.example:443/media/a.png", "https://partner.example:443/media/a.png"},
	} {
		if got := rewriteMediaReference(test.raw, keys, test.site); got != test.want {
			t.Errorf("site %s, link %s = %s, want %s", test.site, test.raw, got, test.want)
		}
	}
}

func TestExportHasNoWritingBrief(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, writing_brief) VALUES (true, 'Say quokka')
		ON CONFLICT (id) DO UPDATE SET writing_brief = EXCLUDED.writing_brief`); err != nil {
		t.Fatal(err)
	}
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	e, err := store.Create(t.Context(), content.Input{Type: "post", Slug: "tea", Lang: "en", Title: "Green tea"}, author)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetStatus(t.Context(), e.ID, "published"); err != nil {
		t.Fatal(err)
	}
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(writeExportBundle(t, pool, store, driver))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	var all strings.Builder
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(&all, r); err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
	}
	if !strings.Contains(all.String(), "Green tea") || strings.Contains(all.String(), "quokka") || strings.Contains(all.String(), "writing_brief") {
		t.Errorf("export = %s, want the entry and no writing brief", all.String())
	}
}

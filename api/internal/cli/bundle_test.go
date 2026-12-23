package cli

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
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
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for y := range 2 {
		for x := range 3 {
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
		{"_type":"sectionCards","cards":[` + card(cover.StorageKey, "One") + `,` + card(poster.StorageKey, "Two") + `]},
		{"_type":"sectionLogos","logos":[{"src":"` + mediaURL(poster.StorageKey) + `","alt":"Logo alt","width":3,"height":2}]}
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

	testdb.Reset(t, pool)
	targetDir := t.TempDir()
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", targetDir)
	t.Setenv("SITE_URL", "https://target.example")

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"entries", "import", "--bundle", bundle}, &stdout, &stderr); code != 0 {
		t.Fatalf("bundle import code = %d, stderr %q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "imported 1 entries and 2 media files" {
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

func writeTestBundle(t *testing.T, dir string, entries string, rows []media.BundleMedia, files []testBundleFile, extra map[string][]byte) {
	t.Helper()
	manifest := exports.Manifest{Format: "json", CreatedAt: time.Now().UTC(), Entries: len(bytes.Split(bytes.TrimSpace([]byte(entries)), []byte("\n")))}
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
	key := "2026/01/image.png"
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
		{"uncompressed size", []bundleMember{{Path: "manifest.json", Size: maxBundleBytes + 1}}, "uncompresses"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := verifyBundle(staticBundleSource{members: tc.members}, 1<<20)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("verify error = %v, want %q", err, tc.want)
			}
		})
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

func writeCollisionBundle(t *testing.T) collisionFixture {
	t.Helper()
	coverBytes := testPNG(t, color.RGBA{R: 120, A: 255})
	posterBytes := testPNG(t, color.RGBA{B: 120, A: 255})
	f := collisionFixture{
		coverID:          uuid.New(),
		coverKey:         "2026/01/cover.png",
		coverBytes:       coverBytes,
		posterID:         uuid.New(),
		posterKey:        "2026/01/poster.png",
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
	card := func(key, title string) string {
		return `{"title":"` + title + `","text":"Card text","image":` + image(key, title+" image") + `,"href":"/card/"}`
	}
	body := `[
		{"_type":"image","src":"` + mediaURL(f.coverKey) + `","alt":"Embedded","width":3,"height":2},
		{"_type":"sectionHero","heading":"Welcome","image":` + image(f.coverKey, "Hero") + `},
		{"_type":"sectionCards","cards":[` + card(f.coverKey, "One") + `,` + card(f.posterKey, "Two") + `]},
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
	writeTestBundle(t, dir, entry, rows, []testBundleFile{
		{path: "media/" + f.coverKey, data: coverBytes},
		{path: "media/" + f.posterKey, data: posterBytes},
	}, nil)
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
	fixture := writeCollisionBundle(t)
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
	text := string(body) + string(seo)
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

func TestEntriesImportBundleCleansStoredFilesWhenEntriesFail(t *testing.T) {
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
			writeBrokenLanguageBundle(t, dir, string(data), fixture)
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

func writeBrokenLanguageBundle(t *testing.T, dir, entries string, fixture collisionFixture) {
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

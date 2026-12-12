package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func pngSized(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFileID(t *testing.T) {
	id := uuid.MustParse("0b6f1c9e-2d4a-4c8e-9f10-123456789abc")
	tests := []struct {
		name string
		ok   bool
	}{
		{id.String() + ".png", true},
		{id.String() + "-1.png", true},
		{id.String() + "-27.webp", true},
		{id.String() + "-0.png", false},
		{id.String() + "-01.png", false},
		{id.String() + "-.png", false},
		{id.String() + "-x.png", false},
		{id.String() + "-1-2.png", false},
		{"photo.png", false},
	}
	for _, tt := range tests {
		got, ok := FileID(tt.name)
		if ok != tt.ok || ok && got != id {
			t.Errorf("FileID(%q) = %v, %v; want ok %v", tt.name, got, ok, tt.ok)
		}
	}
}

func TestReplacementKeyCountsUp(t *testing.T) {
	id := uuid.MustParse("0b6f1c9e-2d4a-4c8e-9f10-123456789abc")
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct{ current, want string }{
		{"2026/11/" + id.String() + ".png", "2026/12/" + id.String() + "-1.jpg"},
		{"2026/11/" + id.String() + "-1.png", "2026/12/" + id.String() + "-2.jpg"},
		{"2026/11/" + uuid.NewString() + "/" + id.String() + ".png", "2026/12/" + id.String() + "-1.jpg"},
	}
	for _, tt := range tests {
		if got := replacementKey(tt.current, id, at, ".jpg"); got != tt.want {
			t.Errorf("replacementKey(%q) = %q, want %q", tt.current, got, tt.want)
		}
	}
}

type tagRecorder struct{ tags [][]string }

func (r *tagRecorder) notify(ctx context.Context, tx pgx.Tx, tags []string) error {
	r.tags = append(r.tags, tags)
	return deploy.RecordTagsTx(ctx, tx, tags)
}

func TestReplaceKeepsIDTextAndFolder(t *testing.T) {
	pool := testdb.Open(t)
	insertMediaLanguage(t, pool, "de")
	driver := &writeOnceDriver{memoryDriver{objects: map[string][]byte{}}}
	recorder := &tagRecorder{}
	store := NewStore(pool, driver, deploy.NotifierFunc(recorder.notify))
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	folder, err := store.CreateFolder(t.Context(), FolderInput{Name: "Photos"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Create(t.Context(), "a.png", "a cat", "on a mat", &folder.ID, bytes.NewReader(pngSized(t, 8, 6)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateText(t.Context(), first.ID, "de", Text{Alt: "eine Katze", Caption: "auf einer Matte"}, user); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE media SET focal_x=0.2, focal_y=0.3 WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	recorder.tags = nil

	got, err := store.Replace(t.Context(), first.ID, "B.PNG", bytes.NewReader(pngSized(t, 12, 9)), 1<<20, user)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if got.ID != first.ID || got.Width == nil || *got.Width != 12 || *got.Height != 9 {
		t.Fatalf("Replace = id %s %v×%v, want id %s 12×9", got.ID, got.Width, got.Height, first.ID)
	}
	if !strings.HasSuffix(got.StorageKey, "/"+first.ID.String()+"-1.png") || got.URL != "/media/"+got.StorageKey {
		t.Fatalf("Replace key %q url %q, want <id>-1.png", got.StorageKey, got.URL)
	}
	if _, ok := driver.objects[first.StorageKey]; ok {
		t.Fatal("old object is still stored")
	}
	if _, ok := driver.objects[got.StorageKey]; !ok {
		t.Fatal("new object is not stored")
	}
	stored, err := store.Get(t.Context(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.StorageKey != got.StorageKey || stored.Filename != "b.png" || stored.Alt != "a cat" || stored.Caption != "on a mat" ||
		stored.FolderID == nil || *stored.FolderID != folder.ID || stored.FocalX != nil || stored.FocalY != nil {
		t.Fatalf("stored after replace = %+v, want new key, same text and folder, focal reset", stored)
	}
	de, err := store.GetText(t.Context(), first.ID, "de")
	if err != nil {
		t.Fatal(err)
	}
	if de.Alt != "eine Katze" || de.Caption != "auf einer Matte" {
		t.Fatalf("de text = %+v, want it kept", de)
	}
	wantTags := []string{"media:" + first.ID.String(), FileTagPrefix + first.StorageKey}
	if len(recorder.tags) != 2 || !slices.Equal(recorder.tags[0], wantTags) || !slices.Equal(recorder.tags[1], wantTags) {
		t.Fatalf("published tags = %v, want %v before and after the old object goes", recorder.tags, wantTags)
	}

	// An entry that still links the first key resolves to the current one.
	texts, err := store.TextsForStorageKeys(t.Context(), []string{first.StorageKey}, "en", true)
	if err != nil {
		t.Fatal(err)
	}
	if text := texts[first.StorageKey]; text.Key != got.StorageKey || text.Alt != "a cat" {
		t.Fatalf("text for old key = %+v, want key %s", text, got.StorageKey)
	}
	// The old key keeps its file's natural size, so an image saved at that
	// size can be told from one the editor sized.
	if text := texts[first.StorageKey]; text.KeyWidth == nil || *text.KeyWidth != 8 || *text.KeyHeight != 6 || *text.Width != 12 {
		t.Fatalf("text for old key = %+v, want key size 8×6 and current size 12×9", text)
	}

	again, err := store.Replace(t.Context(), first.ID, "c.png", bytes.NewReader(pngSized(t, 12, 9)), 1<<20, user)
	if err != nil {
		t.Fatalf("second Replace: %v", err)
	}
	if !strings.HasSuffix(again.StorageKey, "/"+first.ID.String()+"-2.png") {
		t.Fatalf("second replace key = %q, want <id>-2.png", again.StorageKey)
	}
}

func TestReplaceKeepsFocalWhenSizeStays(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &memoryDriver{objects: map[string][]byte{}}, deploy.NotifierFunc(deploy.RecordTagsTx))
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	item, err := store.Create(t.Context(), "a.png", "", "", nil, bytes.NewReader(pngSized(t, 8, 6)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE media SET focal_x=0.2, focal_y=0.3 WHERE id=$1`, item.ID); err != nil {
		t.Fatal(err)
	}
	got, err := store.Replace(t.Context(), item.ID, "b.png", bytes.NewReader(pngSized(t, 8, 6)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	if got.FocalX == nil || *got.FocalX != 0.2 || got.FocalY == nil || *got.FocalY != 0.3 {
		t.Fatalf("focal = %v,%v, want 0.2,0.3 kept", got.FocalX, got.FocalY)
	}
}

func TestReplaceRefusesAnotherKindAndChangesNothing(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx))
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	item, err := store.Create(t.Context(), "a.png", "", "", nil, bytes.NewReader(pngSized(t, 8, 6)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Replace(t.Context(), item.ID, "doc.pdf", strings.NewReader("%PDF-1.4\n%%EOF\n"), 1<<20, user)
	var validation ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("Replace with a PDF: err = %v, want ValidationError", err)
	}
	stored, err := store.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.StorageKey != item.StorageKey || stored.MIME != "image/png" || len(driver.objects) != 1 {
		t.Fatalf("after refused replace: key %s mime %s objects %d, want nothing changed", stored.StorageKey, stored.MIME, len(driver.objects))
	}
}

func TestReplaceOthersFileNeedsManageAny(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx))
	owner := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	item, err := store.Create(t.Context(), "a.png", "", "", nil, bytes.NewReader(pngSized(t, 8, 6)), 1<<20, owner)
	if err != nil {
		t.Fatal(err)
	}
	other := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	if _, err := store.Replace(t.Context(), item.ID, "b.png", bytes.NewReader(pngSized(t, 12, 9)), 1<<20, other); !errors.Is(err, ErrForbidden) {
		t.Fatalf("author replacing another's file: err = %v, want ErrForbidden", err)
	}
	if len(driver.objects) != 1 {
		t.Fatalf("objects = %d after refused replace, want 1", len(driver.objects))
	}
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	if _, err := store.Replace(t.Context(), item.ID, "b.png", bytes.NewReader(pngSized(t, 12, 9)), 1<<20, editor); err != nil {
		t.Fatalf("editor replacing another's file: %v", err)
	}
}

// failDeleteDriver fails every Delete while fail is set.
type failDeleteDriver struct {
	memoryDriver
	fail bool
}

func (d *failDeleteDriver) Delete(ctx context.Context, key string) error {
	if d.fail {
		return errors.New("storage is down")
	}
	return d.memoryDriver.Delete(ctx, key)
}

// Once the row update commits, the replace has happened: a failed delete of
// the old object must not report it as failed, and the cleanup job must still
// remove that object and purge it later.
func TestReplaceSucceedsWhenTheOldObjectStaysForCleanup(t *testing.T) {
	pool := testdb.Open(t)
	driver := &failDeleteDriver{memoryDriver: memoryDriver{objects: map[string][]byte{}}}
	recorder := &tagRecorder{}
	notify := deploy.NotifierFunc(recorder.notify)
	store := NewStore(pool, driver, notify)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	item, err := store.Create(t.Context(), "a.png", "", "", nil, bytes.NewReader(pngSized(t, 8, 6)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	recorder.tags = nil
	driver.fail = true
	got, err := store.Replace(t.Context(), item.ID, "b.png", bytes.NewReader(pngSized(t, 12, 9)), 1<<20, user)
	if err != nil {
		t.Fatalf("Replace with a failing delete: %v, want success", err)
	}
	if got.StorageKey == item.StorageKey {
		t.Fatal("Replace kept the old key")
	}
	if _, ok := driver.objects[item.StorageKey]; !ok {
		t.Fatal("old object gone although its delete failed")
	}
	var left int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media_replaced_objects WHERE storage_key=$1 AND media_id=$2`, item.StorageKey, item.ID).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 1 {
		t.Fatalf("media_replaced_objects rows = %d, want the old key recorded for cleanup", left)
	}

	driver.fail = false
	recorder.tags = nil
	if err := NewCleanupWorker(pool, driver, notify).Work(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := driver.objects[item.StorageKey]; ok {
		t.Fatal("cleanup left the old object")
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media_replaced_objects`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	wantTags := []string{"media:" + item.ID.String(), FileTagPrefix + item.StorageKey}
	if left != 0 || len(recorder.tags) != 1 || !slices.Equal(recorder.tags[0], wantTags) {
		t.Fatalf("after cleanup: %d rows, tags %v; want 0 rows and one purge of %v", left, recorder.tags, wantTags)
	}
}

// A replaced-object row whose key a media row still stores, here because a
// row was written by hand, must never delete that current file.
func TestCleanupNeverDeletesACurrentFile(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{}}
	notify := deploy.NotifierFunc(deploy.RecordTagsTx)
	store := NewStore(pool, driver, notify)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	item, err := store.Create(t.Context(), "a.png", "", "", nil, bytes.NewReader(pngSized(t, 8, 6)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO media_replaced_objects (storage_key,media_id) VALUES ($1,$2)`, item.StorageKey, item.ID); err != nil {
		t.Fatal(err)
	}
	if err := NewCleanupWorker(pool, driver, notify).Work(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := driver.objects[item.StorageKey]; !ok {
		t.Fatal("cleanup deleted the file a media row still stores")
	}
	var left int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media_replaced_objects`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("media_replaced_objects rows = %d, want the stray row dropped", left)
	}
}

// The usage index matches a file by the media id in a key, so an entry that
// links the key from before a replace, or the new <id>-<n> key, counts as a
// use after any later save.
func TestReferencesFollowAReplacedFile(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool, &memoryDriver{objects: map[string][]byte{}}, deploy.NotifierFunc(deploy.RecordTagsTx))
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	item, err := store.Create(ctx, "a.png", "", "", nil, bytes.NewReader(pngSized(t, 8, 6)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(slug, key string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id,type,slug,lang,translation_group,status,title,body,seo)
			VALUES ($1,'post',$2,(SELECT code FROM languages WHERE is_default),$3,'draft','T',$4::jsonb,$5::jsonb)`,
			id, slug, uuid.New(), `[{"_type":"image","src":"/media/`+key+`","alt":""}]`, `{"og_image":"/media/`+key+`"}`); err != nil {
			t.Fatal(err)
		}
		return id
	}
	uses := func(entry uuid.UUID) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM media_references WHERE media_id=$1 AND entry_id=$2`, item.ID, entry).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := insert("before", item.StorageKey)
	replaced, err := store.Replace(ctx, item.ID, "b.png", bytes.NewReader(pngSized(t, 12, 9)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET body=body||'[{"_type":"block","children":[]}]'::jsonb WHERE id=$1`, before); err != nil {
		t.Fatal(err)
	}
	if n := uses(before); n != 2 {
		t.Errorf("entry linking the pre-replace key: %d uses after a save, want body and share image", n)
	}
	if n := uses(insert("after", replaced.StorageKey)); n != 2 {
		t.Errorf("entry linking the <id>-<n> key: %d uses, want body and share image", n)
	}
}

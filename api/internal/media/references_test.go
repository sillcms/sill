package media

import (
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

// TestPendingUploadPathIsNotAUse puts a signed upload's pending path in an
// entry before the upload completes. The pending file is not in the library,
// and completion moves it to a new key, so neither before nor after does the
// entry count as a use.
func TestPendingUploadPathIsNotAUse(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	driver := &signingMemoryDriver{memoryDriver{objects: map[string][]byte{}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx))
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}

	data := pngWithText(t)
	grant, err := store.CreateSignedUpload(ctx, "photo.png", "image/png", nil, int64(len(data)), 1<<20, user)
	if err != nil {
		t.Fatal(err)
	}
	var pendingKey string
	if err := pool.QueryRow(ctx, `SELECT storage_key FROM media WHERE id=$1`, grant.ID).Scan(&pendingKey); err != nil {
		t.Fatal(err)
	}
	body := `[{"_type":"image","src":"/media/` + pendingKey + `","alt":""}]`
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id,type,slug,lang,translation_group,status,title,body,seo)
		VALUES ($1,'post','pending-path',(SELECT code FROM languages WHERE is_default),$2,'draft','Pending path',$3::jsonb,'{}')`,
		uuid.New(), uuid.New(), body); err != nil {
		t.Fatal(err)
	}
	uses := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM media_references WHERE media_id=$1`, grant.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := uses(); n != 0 {
		t.Fatalf("pending upload has %d uses, want 0", n)
	}
	driver.objects[pendingKey] = data
	if _, err := store.CompleteSignedUpload(ctx, grant.ID, 1<<20, user); err != nil {
		t.Fatal(err)
	}
	if n := uses(); n != 0 {
		t.Fatalf("completed upload has %d uses from its old pending path, want 0", n)
	}
}

// TestUnchangedSaveKeepsReferences checks that a save which rewrites the body
// with the same value leaves media_references alone rather than rescanning.
// The rows are removed by hand first, so a rescan would show by restoring them.
func TestUnchangedSaveKeepsReferences(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	id, key := uuid.New(), "2026/12/"+uuid.NewString()+".png"
	if _, err := pool.Exec(ctx, `INSERT INTO media (id,storage_key,filename,mime,size,sha256,status) VALUES ($1,$2,'a.png','image/png',1,'','live')`, id, key); err != nil {
		t.Fatal(err)
	}
	entry := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO entries (id,type,slug,lang,translation_group,status,title,body,seo)
		VALUES ($1,'post','same-body',(SELECT code FROM languages WHERE is_default),$2,'draft','Same',$3::jsonb,'{}')`,
		entry, uuid.New(), `[{"_type":"image","src":"/media/`+key+`","alt":""}]`); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM media_references WHERE entry_id=$1`, entry).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 1 {
		t.Fatalf("after insert: %d references, want 1", n)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM media_references WHERE entry_id=$1`, entry); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET title='Renamed',body=body,seo=seo,cover_media_id=cover_media_id WHERE id=$1`, entry); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Fatalf("unchanged save rescanned the body: %d references, want 0", n)
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET body=body||'[]'::jsonb||'[{"_type":"block","children":[]}]'::jsonb WHERE id=$1`, entry); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 1 {
		t.Fatalf("changed body: %d references, want 1", n)
	}
}

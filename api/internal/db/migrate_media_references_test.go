package db_test

import (
	"context"
	"maps"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/media"
	"gocms/api/internal/testdb"
)

// mainUsageSQL is the usage query from before migration 83: it scans every
// entry's and draft's body and share image for the file's path. It returns
// each using entry with the first slot that applies.
const mainUsageSQL = `SELECT e.id,
		CASE WHEN e.cover_media_id=$1 OR d.cover_media_id=$1 THEN 'cover'
			WHEN strpos(e.body::text,$2)>0 OR strpos(COALESCE(d.body::text,''),$2)>0 THEN 'body'
			ELSE 'share image' END
	FROM entries e LEFT JOIN entry_drafts d ON d.entry_id=e.id
	WHERE e.cover_media_id=$1 OR strpos(e.body::text,$2)>0 OR strpos(COALESCE(e.seo->>'og_image',''),$2)>0
		OR d.cover_media_id=$1 OR strpos(COALESCE(d.body::text,''),$2)>0 OR strpos(COALESCE(d.seo->>'og_image',''),$2)>0`

// TestMigration083MatchesTheBodyScan builds a database as main left it, with
// entries and drafts that use files in every slot, records what the old body
// scan reports, then runs migration 83 and checks the usage route and the
// list's use counts report the same entries and slots.
func TestMigration083MatchesTheBodyScan(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	// Restore the schema whatever happens, so later tests see migrations 83 and 93.
	// t.Context is already cancelled when cleanups run.
	t.Cleanup(func() {
		// Rerunning 83 puts back its media_references_refresh, so 93 must run
		// again on top of it.
		if _, err := pool.Exec(context.Background(), `DELETE FROM goose_db_version WHERE version_id = 93`); err != nil {
			t.Errorf("rerun migration 93: %v", err)
		}
		if err := db.Migrate(context.Background(), pool); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})
	if _, err := pool.Exec(ctx, `DROP TABLE media_references;
		DROP TRIGGER media_references_entry_sync ON entries;
		DROP TRIGGER media_references_draft_sync ON entry_drafts;
		DROP FUNCTION media_references_entry_sync(), media_references_draft_sync(),
			media_references_refresh(uuid, boolean, uuid, jsonb, jsonb), media_reference_keys(text);
		DELETE FROM goose_db_version WHERE version_id = 83`); err != nil {
		t.Fatalf("return to main's schema: %v", err)
	}

	files := map[string]uuid.UUID{}
	keys := map[string]string{}
	for _, name := range []string{"cover", "body", "share", "draft", "html", "suffix", "subpath", "nested", "overlap", "signed", "unused"} {
		id := uuid.New()
		files[name], keys[name] = id, "2026/12/"+id.String()+".png"
		if name == "signed" {
			keys[name] = "2026/12/" + uuid.NewString() + "/" + id.String() + ".png"
		}
		if _, err := pool.Exec(ctx, `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status)
			VALUES ($1, $2, $3, 'image/png', 1, '', 'live')`, id, keys[name], name+".png"); err != nil {
			t.Fatalf("insert media %s: %v", name, err)
		}
	}
	path := func(name string) string { return "/media/" + keys[name] }
	entry := func(slug, status, body, seo string, cover *uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id,type,slug,lang,translation_group,status,title,body,seo,cover_media_id)
			VALUES ($1,'post',$2,(SELECT code FROM languages WHERE is_default),$3,$4,$2,$5::jsonb,$6::jsonb,$7)`,
			id, slug, uuid.New(), status, body, seo, cover); err != nil {
			t.Fatalf("insert entry %s: %v", slug, err)
		}
		return id
	}
	image := func(name string) string { return `[{"_type":"image","src":"` + path(name) + `","alt":""}]` }
	cover := files["cover"]
	entry("cover-and-body", "published", image("body"), "{}", &cover)
	entry("cover-in-body-too", "draft", image("cover"), "{}", &cover)
	entry("share-absolute", "draft", "[]", `{"og_image":"https://example.test`+path("share")+`"}`, nil)
	entry("prose", "published", `[{"_type":"block","children":[{"_type":"span","text":"See `+path("body")+`."}]}]`, "{}", nil)
	entry("html", "published", `[{"_type":"html","html":"<img src=\"`+path("html")+`\" alt=\"\">"}]`, "{}", nil)
	// The old scan matched the path as a prefix of any longer text.
	entry("suffix", "published", `[{"_type":"block","children":[{"_type":"span","text":"`+path("suffix")+`x"}]}]`, "{}", nil)
	entry("subpath", "draft", `[{"_type":"block","children":[{"_type":"span","text":"`+path("subpath")+`/extra"}]}]`, `{"og_image":"`+path("suffix")+`?w=1"}`, nil)
	entry("nested", "published", `[{"_type":"block","children":[{"_type":"span","text":"/media/x`+path("nested")+`"}]}]`, "{}", nil)
	// /media/media/<key> holds two overlapping /media/ occurrences.
	entry("overlap", "published", `[{"_type":"block","children":[{"_type":"span","text":"/media`+path("overlap")+`"}]}]`, "{}", nil)
	entry("signed", "published", image("signed"), "{}", nil)
	entry("no-files", "published", `[{"_type":"block","children":[{"_type":"span","text":"/media/ nothing"}]}]`, "{}", nil)
	live := entry("live-with-draft", "published", image("body"), "{}", nil)
	if _, err := pool.Exec(ctx, `INSERT INTO entry_drafts (entry_id,type,slug,lang,title,body,seo,cover_media_id)
		SELECT id,type,slug,lang,'Draft',$2::jsonb,$3::jsonb,$4 FROM entries WHERE id=$1`,
		live, image("draft"), `{"og_image":"`+path("share")+`"}`, files["html"]); err != nil {
		t.Fatalf("insert draft: %v", err)
	}

	before := map[uuid.UUID]map[uuid.UUID]string{}
	for name, id := range files {
		before[id] = mainUsage(t, pool, id, path(name))
	}
	if n := len(before[files["unused"]]); n != 0 {
		t.Fatalf("fixture: unused file has %d uses on main", n)
	}

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := media.NewStore(pool, nil, deploy.NotifierFunc(deploy.RecordTagsTx))
	editor := &auth.User{ID: uuid.New(), Role: auth.RoleEditor}
	page, err := store.ListPage(ctx, media.ListFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[uuid.UUID]int{}
	for _, it := range page.Items {
		counts[it.ID] = it.UseCount
	}
	for name, id := range files {
		usage, err := store.Usage(ctx, id, editor)
		if err != nil {
			t.Fatalf("usage %s: %v", name, err)
		}
		after := map[uuid.UUID]string{}
		for _, u := range usage.Uses {
			after[u.EntryID] = u.Slot
		}
		if !maps.Equal(after, before[id]) || usage.Hidden != 0 {
			t.Errorf("%s usage after migration = %v (hidden %d), main reported %v", name, after, usage.Hidden, before[id])
		}
		if counts[id] != len(before[id]) {
			t.Errorf("%s use_count = %d, main reported %d entries", name, counts[id], len(before[id]))
		}
	}
}

// mainUsage runs mainUsageSQL for one file and maps each entry to its slot.
func mainUsage(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, path string) map[uuid.UUID]string {
	t.Helper()
	rows, err := pool.Query(t.Context(), mainUsageSQL, id, path)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[uuid.UUID]string{}
	for rows.Next() {
		var entry uuid.UUID
		var slot string
		if err := rows.Scan(&entry, &slot); err != nil {
			t.Fatal(err)
		}
		out[entry] = slot
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

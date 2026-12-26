package terms_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func tagInput(slug, lang string) terms.Input {
	in := validInput(slug, lang)
	in.Taxonomy = "tag"
	return in
}

// redirectRow returns the target and term owner of the redirect at source, or
// ok false when there is none.
func redirectRow(t *testing.T, pool *pgxpool.Pool, source string) (target string, owner *uuid.UUID, ok bool) {
	t.Helper()
	err := pool.QueryRow(t.Context(), `SELECT target, term_id FROM redirects WHERE source_path = $1`, source).Scan(&target, &owner)
	if err != nil {
		return "", nil, false
	}
	return target, owner, true
}

func TestUpdateSlugRecordsRedirect(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	ctx := t.Context()

	first, second, third := uniqueSlug("first"), uniqueSlug("second"), uniqueSlug("third")
	term, err := store.Create(ctx, tagInput(first, "de"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	notifier.Reset()
	_, redirect, err := store.Update(ctx, term.ID, tagInput(second, "de"), false)
	if err != nil {
		t.Fatalf("rename term: %v", err)
	}
	firstPath, secondPath, thirdPath := "/de/tag/"+first+"/", "/de/tag/"+second+"/", "/de/tag/"+third+"/"
	if redirect == nil || redirect.SourcePath != firstPath || redirect.Target != secondPath {
		t.Fatalf("redirect = %+v, want %s -> %s", redirect, firstPath, secondPath)
	}
	target, owner, ok := redirectRow(t, pool, firstPath)
	if !ok || target != secondPath || owner == nil || *owner != term.ID {
		t.Fatalf("stored redirect = %q owner %v (found %v), want %s owned by the term", target, owner, ok, secondPath)
	}
	if !hasTag(notifier.Tags(), "redirects") {
		t.Fatalf("rename tags %v missing redirects", notifier.Tags())
	}

	if _, _, err := store.Update(ctx, term.ID, tagInput(third, "de"), false); err != nil {
		t.Fatalf("rename term again: %v", err)
	}
	if target, _, _ := redirectRow(t, pool, firstPath); target != thirdPath {
		t.Fatalf("first address redirects to %q, want the chain collapsed to %s", target, thirdPath)
	}

	_, redirect, err = store.Update(ctx, term.ID, tagInput(first, "de"), false)
	if err != nil {
		t.Fatalf("rename term back: %v", err)
	}
	if _, _, ok := redirectRow(t, pool, firstPath); ok {
		t.Fatal("redirect away from the term's current address was kept")
	}
	if redirect == nil || redirect.SourcePath != thirdPath {
		t.Fatalf("rename back redirect = %+v, want one from %s", redirect, thirdPath)
	}

	notifier.Reset()
	in := tagInput(first, "de")
	in.Name = "Only the name changes"
	_, redirect, err = store.Update(ctx, term.ID, in, false)
	if err != nil {
		t.Fatalf("rename display name: %v", err)
	}
	if redirect != nil || hasTag(notifier.Tags(), "redirects") {
		t.Fatalf("name change redirect = %+v, tags %v; want no redirect", redirect, notifier.Tags())
	}
}

func TestUpdateSlugRespectsManagedRedirect(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	redirectStore := redirects.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	from, to := uniqueSlug("from"), uniqueSlug("to")
	term, err := store.Create(ctx, tagInput(from, "en"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	if _, err := redirectStore.Create(ctx, redirects.Input{SourcePath: "/tag/" + to + "/", Target: "/elsewhere/", Status: 301}, nil); err != nil {
		t.Fatalf("create managed redirect: %v", err)
	}
	if _, _, err := store.Update(ctx, term.ID, tagInput(to, "en"), false); err == nil {
		t.Fatal("rename over a managed redirect succeeded without redirects:manage")
	} else {
		var validation redirects.ValidationError
		if !errors.As(err, &validation) || validation.Field != "slug" {
			t.Fatalf("error = %T %v, want a slug ValidationError", err, err)
		}
	}
	if _, _, err := store.Update(ctx, term.ID, tagInput(to, "en"), true); err != nil {
		t.Fatalf("rename with redirects:manage: %v", err)
	}
	if _, _, ok := redirectRow(t, pool, "/tag/"+to+"/"); ok {
		t.Fatal("managed redirect still shadows the renamed term")
	}

	// An editor who edits a term's redirect takes it over.
	row, err := redirectStore.GetBySourcePath(ctx, "/tag/"+from+"/")
	if err != nil {
		t.Fatalf("load term redirect: %v", err)
	}
	if _, err := redirectStore.Update(ctx, row.ID, redirects.Input{SourcePath: row.SourcePath, Target: "/kept/", Status: 301}); err != nil {
		t.Fatalf("edit term redirect: %v", err)
	}
	if _, owner, _ := redirectRow(t, pool, row.SourcePath); owner != nil {
		t.Fatalf("edited redirect owner = %v, want none", owner)
	}
}

func TestUpdateSlugRespectsRedirectPatterns(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	redirectStore := redirects.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	from, blocked, free := uniqueSlug("from"), uniqueSlug("blocked"), uniqueSlug("free")
	term, err := store.Create(ctx, tagInput(from, "en"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	for _, source := range []string{"/tag/" + blocked + "/*", "/tag/" + from + "/*"} {
		if _, err := redirectStore.Create(ctx, redirects.Input{SourcePath: source, Target: "/away/", Status: 301}, nil); err != nil {
			t.Fatalf("create pattern %s: %v", source, err)
		}
	}
	for _, manage := range []bool{false, true} {
		_, _, err := store.Update(ctx, term.ID, tagInput(blocked, "en"), manage)
		var validation redirects.ValidationError
		if !errors.As(err, &validation) || validation.Field != "slug" {
			t.Fatalf("rename under a pattern (manage %v) error = %T %v, want a slug ValidationError", manage, err, err)
		}
	}

	_, redirect, err := store.Update(ctx, term.ID, tagInput(free, "en"), false)
	if err != nil {
		t.Fatalf("rename away from a patterned address: %v", err)
	}
	if redirect != nil {
		t.Fatalf("redirect = %+v, want none while a pattern covers the old address", redirect)
	}
	if _, _, ok := redirectRow(t, pool, "/tag/"+from+"/"); ok {
		t.Fatal("exact redirect recorded over the pattern that covers the old address")
	}
}

func TestMergeMovesEntriesTranslationsAndAddress(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	contentStore := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	merged, err := store.Create(ctx, tagInput(uniqueSlug("merged"), "en"))
	if err != nil {
		t.Fatalf("create merged term: %v", err)
	}
	kept, err := store.Create(ctx, tagInput(uniqueSlug("kept"), "en"))
	if err != nil {
		t.Fatalf("create kept term: %v", err)
	}
	germanInput := tagInput(uniqueSlug("german"), "de")
	germanInput.TranslationGroup = &merged.TranslationGroup
	german, err := store.Create(ctx, germanInput)
	if err != nil {
		t.Fatalf("create german translation: %v", err)
	}
	childInput := tagInput(uniqueSlug("child"), "en")
	childInput.ParentID = &merged.ID
	child, err := store.Create(ctx, childInput)
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	onlyMerged := createEntry(t, pool, contentStore, uniqueSlug("only-merged"))
	both := createEntry(t, pool, contentStore, uniqueSlug("both"))
	if err := store.SetEntryTerms(ctx, onlyMerged.ID, []uuid.UUID{merged.ID}); err != nil {
		t.Fatalf("tag entry: %v", err)
	}
	if err := store.SetEntryTerms(ctx, both.ID, []uuid.UUID{merged.ID, kept.ID}); err != nil {
		t.Fatalf("tag entry: %v", err)
	}
	// An earlier rename left a redirect the merged term owns.
	oldSlug := merged.Slug
	merged, _, err = store.Update(ctx, merged.ID, tagInput(uniqueSlug("renamed"), "en"), false)
	if err != nil {
		t.Fatalf("rename merged term: %v", err)
	}
	notifier.Reset()

	result, err := store.Merge(ctx, merged.ID, kept.ID, false)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	keptPath := "/tag/" + kept.Slug + "/"
	if result.Term.ID != kept.ID || result.EntriesMoved != 2 {
		t.Fatalf("result = %+v, want kept term and 2 entries moved", result)
	}
	if result.Redirect == nil || result.Redirect.SourcePath != "/tag/"+merged.Slug+"/" || result.Redirect.Target != keptPath {
		t.Fatalf("redirect = %+v, want /tag/%s/ -> %s", result.Redirect, merged.Slug, keptPath)
	}
	for _, source := range []string{"/tag/" + merged.Slug + "/", "/tag/" + oldSlug + "/"} {
		target, owner, ok := redirectRow(t, pool, source)
		if !ok || target != keptPath || owner == nil || *owner != kept.ID {
			t.Fatalf("redirect at %s = %q owner %v (found %v), want %s owned by the kept term", source, target, owner, ok, keptPath)
		}
	}
	for _, entry := range []content.Entry{onlyMerged, both} {
		assigned, err := store.EntryTerms(ctx, entry.ID)
		if err != nil {
			t.Fatalf("entry terms: %v", err)
		}
		if len(assigned) != 1 || assigned[0].ID != kept.ID {
			t.Fatalf("entry %s terms = %+v, want only the kept term", entry.Slug, assigned)
		}
	}
	if _, err := store.Get(ctx, merged.ID); !errors.Is(err, terms.ErrNotFound) {
		t.Fatalf("merged term still exists: %v", err)
	}
	german, err = store.Get(ctx, german.ID)
	if err != nil {
		t.Fatalf("load german translation: %v", err)
	}
	if german.TranslationGroup != kept.TranslationGroup {
		t.Fatalf("german translation group = %s, want the kept term's %s", german.TranslationGroup, kept.TranslationGroup)
	}
	child, err = store.Get(ctx, child.ID)
	if err != nil {
		t.Fatalf("load child: %v", err)
	}
	if child.ParentID != nil {
		t.Fatalf("child parent = %v, want the merged term's parent (none)", child.ParentID)
	}
	tags := notifier.Tags()
	for _, want := range []string{"term:" + merged.ID.String(), "term:" + kept.ID.String(), "term:" + german.ID.String(),
		"term:" + child.ID.String(), "list:post:en", "redirects"} {
		if !hasTag(tags, want) {
			t.Fatalf("merge tags %v missing %q", tags, want)
		}
	}
}

func TestMergeKeepsKeptTermsTranslation(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	store := terms.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	create := func(slug, lang string, group *uuid.UUID) terms.Term {
		t.Helper()
		in := tagInput(uniqueSlug(slug), lang)
		in.TranslationGroup = group
		term, err := store.Create(ctx, in)
		if err != nil {
			t.Fatalf("create %s: %v", slug, err)
		}
		return term
	}
	merged := create("merged", "en", nil)
	mergedGerman := create("merged-de", "de", &merged.TranslationGroup)
	kept := create("kept", "en", nil)
	keptGerman := create("kept-de", "de", &kept.TranslationGroup)

	if _, err := store.Merge(ctx, merged.ID, kept.ID, false); err != nil {
		t.Fatalf("merge: %v", err)
	}
	for _, check := range []struct {
		term  terms.Term
		group uuid.UUID
	}{{mergedGerman, merged.TranslationGroup}, {keptGerman, kept.TranslationGroup}} {
		got, err := store.Get(ctx, check.term.ID)
		if err != nil {
			t.Fatalf("load %s: %v", check.term.Slug, err)
		}
		if got.TranslationGroup != check.group {
			t.Fatalf("%s group = %s, want %s", got.Slug, got.TranslationGroup, check.group)
		}
	}
}

func TestMoveRedirectsEveryArchivePage(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	contentStore := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	term, err := store.Create(ctx, tagInput(uniqueSlug("paged"), "en"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	kept, err := store.Create(ctx, tagInput(uniqueSlug("kept"), "en"))
	if err != nil {
		t.Fatalf("create kept term: %v", err)
	}
	// Eleven published entries fill two archive pages; the draft does not count.
	for i := range 12 {
		entry := createEntry(t, pool, contentStore, uniqueSlug("paged-entry"))
		if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{term.ID}); err != nil {
			t.Fatalf("tag entry: %v", err)
		}
		if i == 11 {
			continue
		}
		if _, err := contentStore.SetStatus(ctx, entry.ID, "published"); err != nil {
			t.Fatalf("publish entry: %v", err)
		}
	}

	oldSlug := term.Slug
	term, _, err = store.Update(ctx, term.ID, tagInput(uniqueSlug("renamed"), "en"), false)
	if err != nil {
		t.Fatalf("rename term: %v", err)
	}
	oldBase, newBase, keptBase := "/tag/"+oldSlug+"/", "/tag/"+term.Slug+"/", "/tag/"+kept.Slug+"/"
	if target, _, _ := redirectRow(t, pool, oldBase+"page/1/"); target != newBase {
		t.Fatalf("page 1 alias redirects to %q, want %s", target, newBase)
	}
	if target, _, _ := redirectRow(t, pool, oldBase+"page/2/"); target != newBase+"page/2/" {
		t.Fatalf("page 2 redirects to %q, want %spage/2/", target, newBase)
	}
	if _, _, ok := redirectRow(t, pool, oldBase+"page/3/"); ok {
		t.Fatal("redirect recorded for a page the archive does not have")
	}

	if _, err := store.Merge(ctx, term.ID, kept.ID, false); err != nil {
		t.Fatalf("merge: %v", err)
	}
	for _, source := range []string{oldBase + "page/2/", newBase + "page/2/"} {
		if target, _, _ := redirectRow(t, pool, source); target != keptBase+"page/2/" {
			t.Fatalf("%s redirects to %q, want %spage/2/", source, target, keptBase)
		}
	}
	for _, source := range []string{oldBase + "page/1/", newBase + "page/1/"} {
		if target, _, _ := redirectRow(t, pool, source); target != keptBase {
			t.Fatalf("%s redirects to %q, want %s", source, target, keptBase)
		}
	}
}

func TestMergeRejectsInvalidPairs(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	tag, err := store.Create(ctx, tagInput(uniqueSlug("tag"), "en"))
	if err != nil {
		t.Fatalf("create tag: %v", err)
	}
	category, err := store.Create(ctx, validInput(uniqueSlug("category"), "en"))
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	for name, into := range map[string]uuid.UUID{"itself": tag.ID, "other taxonomy": category.ID, "missing": uuid.New()} {
		_, err := store.Merge(ctx, tag.ID, into, true)
		var validation terms.ValidationError
		if !errors.As(err, &validation) || validation.Field != "into_id" {
			t.Fatalf("merge into %s error = %T %v, want an into_id ValidationError", name, err, err)
		}
	}
	if _, err := store.Merge(ctx, uuid.New(), tag.ID, true); !errors.Is(err, terms.ErrNotFound) {
		t.Fatalf("merge of a missing term error = %v, want ErrNotFound", err)
	}
	if _, err := store.Get(ctx, tag.ID); err != nil {
		t.Fatalf("rejected merge removed the term: %v", err)
	}
}

func TestUpdateSlugRespectsNamedRedirectPatterns(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	redirectStore := redirects.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	from, blocked, free := uniqueSlug("from"), uniqueSlug("blocked"), uniqueSlug("free")
	term, err := store.Create(ctx, tagInput(from, "en"))
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	for _, source := range []string{"/:section/" + blocked + "/", "/:section/" + from + "/"} {
		if _, err := redirectStore.Create(ctx, redirects.Input{SourcePath: source, Target: "/away/", Status: 301}, nil); err != nil {
			t.Fatalf("create pattern %s: %v", source, err)
		}
	}
	_, _, err = store.Update(ctx, term.ID, tagInput(blocked, "en"), true)
	var validation redirects.ValidationError
	if !errors.As(err, &validation) || validation.Field != "slug" {
		t.Fatalf("rename under a :name pattern error = %T %v, want a slug ValidationError", err, err)
	}

	_, redirect, err := store.Update(ctx, term.ID, tagInput(free, "en"), false)
	if err != nil {
		t.Fatalf("rename away from a patterned address: %v", err)
	}
	if redirect != nil {
		t.Fatalf("redirect = %+v, want none while a :name pattern covers the old address", redirect)
	}
	if _, _, ok := redirectRow(t, pool, "/tag/"+from+"/"); ok {
		t.Fatal("exact redirect recorded over the :name pattern that covers the old address")
	}
}

func TestBulkDeleteRedirectsArchiveAddresses(t *testing.T) {
	pool := testdb.Open(t)
	addLanguage(t, pool, "de")
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	contentStore := content.NewStore(pool, &testdb.Notifier{})
	redirectStore := redirects.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	paged := createTerm(t, store, tagInput(uniqueSlug("paged"), "en"))
	// Eleven published entries fill two archive pages.
	for range 11 {
		entry := createEntry(t, pool, contentStore, uniqueSlug("paged-entry"))
		if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{paged.ID}); err != nil {
			t.Fatalf("tag entry: %v", err)
		}
		if _, err := contentStore.SetStatus(ctx, entry.ID, "published"); err != nil {
			t.Fatalf("publish entry: %v", err)
		}
	}
	oldSlug := uniqueSlug("old")
	german := createTerm(t, store, tagInput(oldSlug, "de"))
	german, _, err := store.Update(ctx, german.ID, tagInput(uniqueSlug("german"), "de"), false)
	if err != nil {
		t.Fatalf("rename term: %v", err)
	}
	pagedBase, germanBase := "/tag/"+paged.Slug+"/", "/de/tag/"+german.Slug+"/"
	if _, err := redirectStore.Create(ctx, redirects.Input{SourcePath: pagedBase + "page/1/", Target: "/kept/", Status: 301}, nil); err != nil {
		t.Fatalf("create managed redirect: %v", err)
	}
	notifier.Reset()

	if err := store.BulkDelete(ctx, []uuid.UUID{paged.ID, german.ID}, false); err != nil {
		t.Fatalf("bulk delete: %v", err)
	}
	for source, want := range map[string]string{
		pagedBase:                  "/blog/",
		pagedBase + "page/2/":      "/blog/",
		pagedBase + "page/1/":      "/kept/",
		germanBase:                 "/de/blog/",
		germanBase + "page/1/":     "/de/blog/",
		"/de/tag/" + oldSlug + "/": "/de/blog/",
	} {
		if target, _, ok := redirectRow(t, pool, source); !ok || target != want {
			t.Fatalf("%s redirects to %q (found %v), want %s", source, target, ok, want)
		}
	}
	if _, _, ok := redirectRow(t, pool, pagedBase+"page/3/"); ok {
		t.Fatal("redirect recorded for a page the archive did not have")
	}
	if !hasTag(notifier.Tags(), "redirects") {
		t.Fatalf("bulk delete tags %v missing redirects", notifier.Tags())
	}
}

func TestDeleteRedirectsArchiveAddress(t *testing.T) {
	pool := testdb.Open(t)
	addLanguage(t, pool, "de")
	notifier := &testdb.Notifier{}
	store := terms.NewStore(pool, notifier)
	ctx := t.Context()

	oldSlug := uniqueSlug("old")
	term := createTerm(t, store, tagInput(oldSlug, "de"))
	term, _, err := store.Update(ctx, term.ID, tagInput(uniqueSlug("gone"), "de"), false)
	if err != nil {
		t.Fatalf("rename term: %v", err)
	}
	notifier.Reset()

	if _, err := store.Delete(ctx, term.ID, false); err != nil {
		t.Fatalf("delete: %v", err)
	}
	base := "/de/tag/" + term.Slug + "/"
	for _, source := range []string{base, base + "page/1/", "/de/tag/" + oldSlug + "/"} {
		if target, _, ok := redirectRow(t, pool, source); !ok || target != "/de/blog/" {
			t.Fatalf("%s redirects to %q (found %v), want /de/blog/", source, target, ok)
		}
	}
	if !hasTag(notifier.Tags(), "redirects") {
		t.Fatalf("delete tags %v missing redirects", notifier.Tags())
	}
}

func TestDeleteSkipsRedirectsThatWouldLoop(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	redirectStore := redirects.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	for _, manage := range []bool{false, true} {
		term := createTerm(t, store, tagInput(uniqueSlug("loop"), "en"))
		archive, via := "/tag/"+term.Slug+"/", "/"+uniqueSlug("via")+"/"
		for _, in := range []redirects.Input{
			{SourcePath: via, Target: archive, Status: 301},
			{SourcePath: "/blog/", Target: via, Status: 301},
		} {
			if _, err := redirectStore.Create(ctx, in, nil); err != nil {
				t.Fatalf("create redirect %s: %v", in.SourcePath, err)
			}
		}
		if _, err := store.Delete(ctx, term.ID, manage); err != nil {
			t.Fatalf("delete (manage %v): %v", manage, err)
		}
		rows, err := pool.Query(ctx, `SELECT source_path, target, status FROM redirects`)
		if err != nil {
			t.Fatalf("list redirects: %v", err)
		}
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (redirects.Redirect, error) {
			var r redirects.Redirect
			err := row.Scan(&r.SourcePath, &r.Target, &r.Status)
			return r, err
		})
		if err != nil {
			t.Fatalf("list redirects: %v", err)
		}
		if hops, loop := redirects.NewTable(list).Follow("/blog/"); loop {
			t.Fatalf("delete (manage %v) closed a redirect loop: %+v", manage, hops)
		}
		if target, _, _ := redirectRow(t, pool, via); target != archive {
			t.Fatalf("%s redirects to %q (manage %v), want it left at %s", via, target, manage, archive)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM redirects WHERE source_path = '/blog/'`); err != nil {
			t.Fatalf("remove blog redirect: %v", err)
		}
	}
}

func TestDeleteInInactiveLanguageKeepsItsPrefix(t *testing.T) {
	pool := testdb.Open(t)
	addLanguage(t, pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "sv") })
	store := terms.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	slug := uniqueSlug("shared")
	swedish := createTerm(t, store, tagInput(slug, "sv"))
	createTerm(t, store, tagInput(slug, "en"))
	if _, err := pool.Exec(ctx, `UPDATE languages SET active = false WHERE code = 'sv'`); err != nil {
		t.Fatalf("deactivate sv: %v", err)
	}
	if _, err := store.Delete(ctx, swedish.ID, false); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if target, _, ok := redirectRow(t, pool, "/tag/"+slug+"/"); ok {
		t.Fatalf("live English archive now redirects to %q", target)
	}
	if target, _, _ := redirectRow(t, pool, "/sv/tag/"+slug+"/"); target != "/sv/blog/" {
		t.Fatalf("/sv/tag/%s/ redirects to %q, want /sv/blog/", slug, target)
	}
}

func TestDeleteRemovesBlogRedirectToDeletedArchive(t *testing.T) {
	pool := testdb.Open(t)
	addLanguage(t, pool, "de")
	store := terms.NewStore(pool, &testdb.Notifier{})
	contentStore := content.NewStore(pool, &testdb.Notifier{})
	redirectStore := redirects.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	paged := createTerm(t, store, tagInput(uniqueSlug("paged"), "en"))
	for range 11 {
		entry := createEntry(t, pool, contentStore, uniqueSlug("paged-entry"))
		if err := store.SetEntryTerms(ctx, entry.ID, []uuid.UUID{paged.ID}); err != nil {
			t.Fatalf("tag entry: %v", err)
		}
		if _, err := contentStore.SetStatus(ctx, entry.ID, "published"); err != nil {
			t.Fatalf("publish entry: %v", err)
		}
	}
	german := createTerm(t, store, tagInput(uniqueSlug("german"), "de"))
	for _, in := range []redirects.Input{
		{SourcePath: "/blog/", Target: "/tag/" + paged.Slug + "/page/2/", Status: 301},
		{SourcePath: "/de/blog/", Target: "/de/tag/" + german.Slug + "/", Status: 301},
	} {
		if _, err := redirectStore.Create(ctx, in, nil); err != nil {
			t.Fatalf("create redirect %s: %v", in.SourcePath, err)
		}
	}

	if err := store.BulkDelete(ctx, []uuid.UUID{paged.ID, german.ID}, true); err != nil {
		t.Fatalf("bulk delete: %v", err)
	}
	for _, source := range []string{"/blog/", "/de/blog/"} {
		if target, _, ok := redirectRow(t, pool, source); ok {
			t.Fatalf("%s still redirects to %q, want the redirect removed", source, target)
		}
	}
	var selfRules int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM redirects WHERE source_path = target`).Scan(&selfRules); err != nil {
		t.Fatalf("count self redirects: %v", err)
	}
	if selfRules != 0 {
		t.Fatalf("%d redirects point at their own source", selfRules)
	}
	if target, _, _ := redirectRow(t, pool, "/de/tag/"+german.Slug+"/"); target != "/de/blog/" {
		t.Fatalf("deleted German archive redirects to %q, want /de/blog/", target)
	}
}

func TestDeleteRemovesPatternsMatchingBlog(t *testing.T) {
	pool := testdb.Open(t)
	addLanguage(t, pool, "de")
	store := terms.NewStore(pool, &testdb.Notifier{})
	redirectStore := redirects.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	english := createTerm(t, store, tagInput(uniqueSlug("english"), "en"))
	german := createTerm(t, store, tagInput(uniqueSlug("german"), "de"))
	for _, in := range []redirects.Input{
		{SourcePath: "/blog/*", Target: "/tag/" + english.Slug + "/", Status: 301},
		{SourcePath: "/de/blog/*", Target: "/de/tag/" + german.Slug + "/", Status: 301},
	} {
		if _, err := redirectStore.Create(ctx, in, nil); err != nil {
			t.Fatalf("create redirect %s: %v", in.SourcePath, err)
		}
	}

	if err := store.BulkDelete(ctx, []uuid.UUID{english.ID, german.ID}, true); err != nil {
		t.Fatalf("bulk delete: %v", err)
	}
	for _, source := range []string{"/blog/*", "/de/blog/*"} {
		if target, _, ok := redirectRow(t, pool, source); ok {
			t.Fatalf("%s now redirects to %q, which it matches itself; want it removed", source, target)
		}
	}
}

func TestDeleteKeepsGoneRuleNamingDeletedArchive(t *testing.T) {
	pool := testdb.Open(t)
	store := terms.NewStore(pool, &testdb.Notifier{})
	redirectStore := redirects.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	gone := createTerm(t, store, tagInput(uniqueSlug("gone"), "en"))
	goneArchive := "/tag/" + gone.Slug + "/"
	if _, err := redirectStore.Create(ctx, redirects.Input{SourcePath: "/blog/", Target: goneArchive, Status: 410}, nil); err != nil {
		t.Fatalf("create 410 rule: %v", err)
	}
	if _, err := store.Delete(ctx, gone.ID, true); err != nil {
		t.Fatalf("delete: %v", err)
	}
	var status int
	var target string
	if err := pool.QueryRow(ctx, `SELECT target, status FROM redirects WHERE source_path = '/blog/'`).Scan(&target, &status); err != nil {
		t.Fatalf("load 410 rule: %v", err)
	}
	if status != 410 || target != goneArchive {
		t.Fatalf("/blog/ rule = %d %q, want the 410 rule left as %s", status, target, goneArchive)
	}
}

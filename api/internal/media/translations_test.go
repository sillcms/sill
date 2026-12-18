package media

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func insertTextMedia(t *testing.T, pool *pgxpool.Pool, key, alt, caption string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	owner := testdb.User(t, pool, "author")
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,caption,sha256,uploaded_by,status)
		VALUES ($1,$2,'image.png','image/png',1,$3,$4,'sha',$5,'live')`, id, key, alt, caption, owner); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	return id
}

func insertMediaLanguage(t *testing.T, pool *pgxpool.Pool, code string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code,url_prefix,is_default) VALUES ($1,$1,false) ON CONFLICT (code) DO NOTHING`, code); err != nil {
		t.Fatalf("insert language %s: %v", code, err)
	}
}

func textStore(pool *pgxpool.Pool) *Store {
	return NewStore(pool, nil, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
}

func TestMediaTextTranslationsAndFallback(t *testing.T) {
	pool := testdb.Open(t)
	insertMediaLanguage(t, pool, "de")
	insertMediaLanguage(t, pool, "fr")
	id := insertTextMedia(t, pool, "2026/12/"+uuid.NewString()+".png", "default alt", "default caption")
	store := textStore(pool)
	owner := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	if _, err := store.UpdateText(t.Context(), id, "de", Text{Alt: "deutsches Alt", Caption: "deutsche Bildunterschrift"}, owner); err != nil {
		t.Fatalf("UpdateText de: %v", err)
	}
	de, err := store.GetText(t.Context(), id, "de")
	if err != nil {
		t.Fatalf("GetText de: %v", err)
	}
	if de.Alt != "deutsches Alt" || de.Caption != "deutsche Bildunterschrift" {
		t.Fatalf("de text = %+v, want translated values", de)
	}
	fallback, err := store.GetText(t.Context(), id, "fr")
	if err != nil {
		t.Fatalf("GetText fr: %v", err)
	}
	if fallback.Alt != "default alt" || fallback.Caption != "default caption" {
		t.Fatalf("fr fallback = %+v, want default values", fallback)
	}
	def, err := store.GetText(t.Context(), id, "en")
	if err != nil {
		t.Fatalf("GetText en: %v", err)
	}
	if def.Alt != "default alt" || def.Caption != "default caption" {
		t.Fatalf("default text = %+v", def)
	}

	if _, err := store.UpdateText(t.Context(), id, "de", Text{Alt: "", Caption: ""}, owner); err != nil {
		t.Fatalf("UpdateText empty de: %v", err)
	}
	empty, err := store.GetText(t.Context(), id, "de")
	if err != nil {
		t.Fatalf("GetText empty de: %v", err)
	}
	if empty.Alt != "" || empty.Caption != "" {
		t.Fatalf("explicit empty de text = %+v, want empty strings rather than fallback", empty)
	}
}

func TestDefaultLanguageIgnoresStaleTranslationRow(t *testing.T) {
	pool := testdb.Open(t)
	key := "2026/12/" + uuid.NewString() + ".png"
	id := insertTextMedia(t, pool, key, "default alt", "default caption")
	if _, err := pool.Exec(t.Context(), `INSERT INTO media_translations (media_id,lang,alt,caption) VALUES ($1,'en','stale alt','stale caption')`, id); err != nil {
		t.Fatalf("insert stale default-language translation: %v", err)
	}
	store := textStore(pool)

	text, err := store.GetText(t.Context(), id, "en")
	if err != nil {
		t.Fatalf("GetText default: %v", err)
	}
	if text.Alt != "default alt" || text.Caption != "default caption" {
		t.Fatalf("GetText default = %+v, want media row values", text)
	}
	items, err := store.ListLocalized(t.Context(), 10, 0, "en")
	if err != nil {
		t.Fatalf("ListLocalized default: %v", err)
	}
	if len(items) != 1 || items[0].Alt != "default alt" || items[0].Caption != "default caption" {
		t.Fatalf("ListLocalized default = %+v, want media row values", items)
	}
	texts, err := store.TextsForStorageKeys(t.Context(), []string{key}, "en", true)
	if err != nil {
		t.Fatalf("TextsForStorageKeys default: %v", err)
	}
	if texts[key].Alt != "default alt" || texts[key].Caption != "default caption" {
		t.Fatalf("TextsForStorageKeys default = %+v, want media row values", texts[key])
	}
}

func TestUpdateTextValidatesOnlyChangedText(t *testing.T) {
	pool := testdb.Open(t)
	insertMediaLanguage(t, pool, "de")
	longAlt := strings.Repeat("a", maxAltRunes+1)
	id := insertTextMedia(t, pool, "2026/12/"+uuid.NewString()+".png", longAlt, "default caption")
	if _, err := pool.Exec(t.Context(), `INSERT INTO media_translations (media_id,lang,alt,caption) VALUES ($1,'de',$2,'translation caption')`, id, longAlt); err != nil {
		t.Fatalf("insert translation: %v", err)
	}
	store := textStore(pool)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	for _, lang := range []string{"", "de"} {
		if _, err := store.UpdateText(t.Context(), id, lang, Text{Alt: longAlt, Caption: "edited caption " + lang}, editor); err != nil {
			t.Fatalf("UpdateText lang %q with unchanged long alt: %v", lang, err)
		}
	}
	if _, err := store.UpdateText(t.Context(), id, "", Text{Alt: longAlt + "b", Caption: "edited caption"}, editor); err == nil {
		t.Fatal("UpdateText accepted a changed over-limit alt")
	}
}

type mediaQueryTracer struct {
	queries int
}

func (t *mediaQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "media_translations") {
		t.queries++
	}
	return ctx
}

func (t *mediaQueryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestTextsForStorageKeysLoadsManyMediaInOneQuery(t *testing.T) {
	pool := testdb.Open(t)
	insertMediaLanguage(t, pool, "de")
	keys := []string{}
	for range 3 {
		key := "2026/12/" + uuid.NewString() + ".png"
		keys = append(keys, key)
		insertTextMedia(t, pool, key, "default alt", "default caption")
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO media_translations (media_id,lang,alt,caption)
		SELECT id, 'de', 'de alt', 'de caption' FROM media WHERE storage_key = $1`, keys[0]); err != nil {
		t.Fatalf("insert translation: %v", err)
	}

	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	tracer := &mediaQueryTracer{}
	cfg.ConnConfig.Tracer = tracer
	traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	t.Cleanup(traced.Close)
	store := textStore(traced)

	texts, err := store.TextsForStorageKeys(t.Context(), keys, "de", false)
	if err != nil {
		t.Fatalf("TextsForStorageKeys: %v", err)
	}
	if len(texts) != len(keys) {
		t.Fatalf("len(texts) = %d, want %d", len(texts), len(keys))
	}
	if texts[keys[0]].Alt != "de alt" || texts[keys[0]].Caption != "de caption" {
		t.Fatalf("translated text = %+v", texts[keys[0]])
	}
	if texts[keys[1]].Alt != "default alt" || texts[keys[1]].Caption != "default caption" {
		t.Fatalf("fallback text = %+v", texts[keys[1]])
	}
	if tracer.queries != 1 {
		t.Fatalf("media translation queries for %d media = %d, want 1", len(keys), tracer.queries)
	}
}

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/model"
	"gocms/api/internal/storage"
)

type plannedMedia struct {
	item      media.ImportItem
	targetID  uuid.UUID
	targetKey string
	create    bool
	write     bool
}

func runVerifiedBundleImport(ctx context.Context, verified *verifiedBundle, pool *pgxpool.Pool, contentStore *content.Store, mediaStore *media.Store, driver storage.Driver, stdout, stderr io.Writer) error {
	if err := checkBundleLanguages(ctx, pool, verified.entries, verified.media); err != nil {
		return err
	}
	plan, err := planBundleMedia(ctx, mediaStore, driver, verified.media)
	if err != nil {
		return err
	}
	entries := append([]content.ImportEntry(nil), verified.entries...)
	if err := rewriteBundleEntryMedia(entries, plan); err != nil {
		return err
	}
	missing, err := entriesMissingFromTarget(ctx, pool, entries)
	if err != nil {
		return err
	}

	creates := []media.ImportItem{}
	writes := []plannedMedia{}
	for _, planned := range plan {
		if planned.create {
			creates = append(creates, planned.item)
			if planned.write {
				writes = append(writes, planned)
			}
		}
	}
	if len(creates) == 0 && len(missing) == 0 {
		return writef(stdout, "imported 0 entries and 0 media files\n")
	}

	written := []string{}
	cleanup := func() {
		for _, key := range written {
			_ = driver.Delete(context.WithoutCancel(ctx), key)
		}
	}
	for _, planned := range writes {
		upload, err := readVerifiedMediaUpload(verified.source, planned.item, verified.maxUpload)
		if err != nil {
			cleanup()
			return err
		}
		if upload.SHA256 != planned.item.Upload.SHA256 || upload.Size != planned.item.Upload.Size || upload.MIME != planned.item.Upload.MIME {
			cleanup()
			return fmt.Errorf("media %s changed while it was being imported", planned.item.ID)
		}
		if err := driver.Put(ctx, planned.targetKey, bytes.NewReader(upload.Data), upload.Size, upload.MIME); err != nil {
			cleanup()
			return fmt.Errorf("store media %s: %w", planned.item.ID, err)
		}
		written = append(written, planned.targetKey)
	}

	var dropped []string
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if len(creates) != 0 {
			if err := mediaStore.ImportRowsTx(ctx, tx, creates); err != nil {
				return fmt.Errorf("import media: %w", err)
			}
		}
		if len(missing) != 0 {
			var err error
			_, dropped, err = contentStore.ImportEntriesTx(ctx, tx, missing)
			if err != nil {
				return fmt.Errorf("import entries: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		cleanup()
		return err
	}
	if err := reportImportWarnings(missing, dropped, stderr); err != nil {
		return err
	}
	return writef(stdout, "imported %d entries and %d media files\n", len(missing), len(creates))
}

func readVerifiedMediaUpload(source bundleSource, item media.ImportItem, maxUpload int64) (media.PreparedUpload, error) {
	r, err := source.Open("media/" + item.StorageKey)
	if err != nil {
		return media.PreparedUpload{}, err
	}
	upload, err := media.PrepareUpload(r, maxUpload)
	closeErr := r.Close()
	if err != nil {
		return media.PreparedUpload{}, fmt.Errorf("media %s: %w", item.ID, err)
	}
	if closeErr != nil {
		return media.PreparedUpload{}, fmt.Errorf("read media %s: %w", item.ID, closeErr)
	}
	return upload, nil
}

func checkBundleLanguages(ctx context.Context, pool *pgxpool.Pool, entries []content.ImportEntry, files []verifiedMedia) error {
	langs := map[string]bool{}
	defaultLang := ""
	rows, err := pool.Query(ctx, `SELECT code, is_default FROM languages`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var isDefault bool
		if err := rows.Scan(&code, &isDefault); err != nil {
			return err
		}
		langs[code] = true
		if isDefault {
			defaultLang = code
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, entry := range entries {
		in := entry.Input
		if !langs[in.Lang] {
			return fmt.Errorf("entry %s/%s/%s language %q is not configured", in.Type, in.Lang, in.Slug, in.Lang)
		}
	}
	for _, file := range files {
		for _, text := range file.item.Texts {
			if !langs[text.Lang] {
				return fmt.Errorf("media %s translation language %q is not configured", file.item.ID, text.Lang)
			}
			if text.Lang == defaultLang {
				return fmt.Errorf("media %s translation language %q is the default language; default text belongs in alt and caption", file.item.ID, text.Lang)
			}
		}
	}
	return nil
}

func planBundleMedia(ctx context.Context, store *media.Store, driver storage.Driver, files []verifiedMedia) ([]plannedMedia, error) {
	ids := []uuid.UUID{}
	keys := []string{}
	for _, file := range files {
		ids = append(ids, file.item.ID)
		keys = append(keys, file.item.StorageKey)
	}
	byID, byKey, err := store.ImportCandidates(ctx, ids, keys)
	if err != nil {
		return nil, fmt.Errorf("check target media: %w", err)
	}
	plan := make([]plannedMedia, 0, len(files))
	for _, file := range files {
		item := file.item
		idHit, hasID := byID[item.ID]
		keyHit, hasKey := byKey[item.StorageKey]
		planned := plannedMedia{item: item, targetID: item.ID, targetKey: item.StorageKey}
		switch {
		case hasID && hasKey && idHit.Item.ID != keyHit.Item.ID:
			return nil, fmt.Errorf("media %s and storage key %q belong to different files in the target library", item.ID, item.StorageKey)
		case hasID || hasKey:
			existing := idHit
			if !hasID {
				existing = keyHit
			}
			if existing.Status != "live" {
				return nil, fmt.Errorf("media %s collides with a pending upload in the target library", item.ID)
			}
			if existing.Item.SHA256 != item.Upload.SHA256 {
				return nil, fmt.Errorf("media %s or storage key %q already exists in the target library with different content", item.ID, item.StorageKey)
			}
			matches, err := storedObjectMatches(ctx, driver, existing.Item.StorageKey, item.Upload)
			if err != nil {
				return nil, err
			}
			if !matches {
				return nil, fmt.Errorf("media %s exists in the target library, but its stored file does not match it", existing.Item.ID)
			}
			planned.targetID = existing.Item.ID
			planned.targetKey = existing.Item.StorageKey
		default:
			planned.create = true
			exists, matches, err := storageObjectExistsAndMatches(ctx, driver, item.StorageKey, item.Upload)
			if err != nil {
				return nil, err
			}
			if exists && !matches {
				return nil, fmt.Errorf("storage key %q already holds a different file in target media storage", item.StorageKey)
			}
			planned.write = !exists
		}
		plan = append(plan, planned)
	}
	return plan, nil
}

func storedObjectMatches(ctx context.Context, driver storage.Driver, key string, upload media.UploadMetadata) (bool, error) {
	exists, matches, err := storageObjectExistsAndMatches(ctx, driver, key, upload)
	if err != nil || !exists {
		return false, err
	}
	return matches, nil
}

func storageObjectExistsAndMatches(ctx context.Context, driver storage.Driver, key string, upload media.UploadMetadata) (bool, bool, error) {
	r, err := driver.Open(ctx, key)
	if errors.Is(err, storage.ErrNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("read target media storage key %q: %w", key, err)
	}
	sum := sha256.New()
	size, copyErr := io.Copy(sum, io.LimitReader(r, upload.Size+1))
	closeErr := r.Close()
	if copyErr != nil {
		return true, false, fmt.Errorf("read target media storage key %q: %w", key, copyErr)
	}
	if closeErr != nil {
		return true, false, fmt.Errorf("read target media storage key %q: %w", key, closeErr)
	}
	matches := size == upload.Size && hex.EncodeToString(sum.Sum(nil)) == upload.SHA256
	return true, matches, nil
}

func rewriteBundleEntryMedia(entries []content.ImportEntry, plan []plannedMedia) error {
	ids := map[uuid.UUID]uuid.UUID{}
	keys := map[string]string{}
	for _, planned := range plan {
		ids[planned.item.ID] = planned.targetID
		keys[planned.item.StorageKey] = planned.targetKey
	}
	for i := range entries {
		in := &entries[i].Input
		if in.CoverMediaID.ID != nil {
			if target, ok := ids[*in.CoverMediaID.ID]; ok {
				id := target
				in.CoverMediaID.ID = &id
			}
		}
		in.Body = rewriteJSONMediaKeys(in.Body, keys)
		in.SEO = rewriteJSONMediaKeys(in.SEO, keys)
		if err := rewriteCustomFieldIDs(in, ids, model.KindMedia); err != nil {
			return fmt.Errorf("entry %s/%s/%s: %w", in.Type, in.Lang, in.Slug, err)
		}
	}
	return nil
}

func rewriteJSONMediaKeys(raw json.RawMessage, keys map[string]string) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return raw
	}
	value, changed := rewriteJSONValueMediaKeys(value, keys)
	if !changed {
		return raw
	}
	out, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return out
}

func rewriteJSONValueMediaKeys(value any, keys map[string]string) (any, bool) {
	changed := false
	switch value := value.(type) {
	case []any:
		for i := range value {
			rewritten, itemChanged := rewriteJSONValueMediaKeys(value[i], keys)
			value[i] = rewritten
			changed = changed || itemChanged
		}
	case map[string]any:
		for key, item := range value {
			if key == "src" || key == "href" || key == "url" || key == "og_image" {
				if raw, ok := item.(string); ok {
					if rewritten := rewriteMediaReference(raw, keys); rewritten != raw {
						value[key] = rewritten
						changed = true
					}
					continue
				}
			}
			rewritten, itemChanged := rewriteJSONValueMediaKeys(item, keys)
			value[key] = rewritten
			changed = changed || itemChanged
		}
	}
	return value, changed
}

func rewriteMediaReference(raw string, keys map[string]string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Path, "/media/") {
		return raw
	}
	if u.Host != "" && !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return raw
	}
	key := strings.TrimPrefix(u.Path, "/media/")
	target, ok := keys[key]
	if !ok || target == key {
		return raw
	}
	u.Scheme, u.Host, u.User, u.Opaque = "", "", nil, ""
	u.Path = "/media/" + target
	u.RawPath = ""
	return u.String()
}

func rewriteCustomFieldIDs(in *content.Input, ids map[uuid.UUID]uuid.UUID, kind model.Kind) error {
	if len(in.Fields) == 0 {
		return nil
	}
	typ, _ := content.DeclaredModel().Type(in.Type)
	values, err := model.ParseValues(in.Fields)
	if err != nil {
		return err
	}
	changed := false
	for _, field := range typ.Fields {
		if field.Kind != kind {
			continue
		}
		raw, ok := values[field.Key]
		if !ok {
			continue
		}
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		value, fieldChanged := rewriteFieldIDValue(value, ids)
		if fieldChanged {
			out, err := json.Marshal(value)
			if err != nil {
				return err
			}
			values[field.Key] = out
			changed = true
		}
	}
	if !changed {
		return nil
	}
	in.Fields, err = values.JSON()
	return err
}

func rewriteFieldIDValue(value any, ids map[uuid.UUID]uuid.UUID) (any, bool) {
	changed := false
	switch value := value.(type) {
	case string:
		id, err := uuid.Parse(value)
		if err != nil {
			return value, false
		}
		if target, ok := ids[id]; ok && target != id {
			return target.String(), true
		}
	case []any:
		for i := range value {
			rewritten, itemChanged := rewriteFieldIDValue(value[i], ids)
			value[i] = rewritten
			changed = changed || itemChanged
		}
	}
	return value, changed
}

type existingBundleEntry struct {
	id          uuid.UUID
	group       uuid.UUID
	status      string
	title       string
	body        json.RawMessage
	seo         json.RawMessage
	publishedAt *time.Time
	publishAt   *time.Time
	cover       *uuid.UUID
	excerpt     string
	fields      json.RawMessage
}

func entriesMissingFromTarget(ctx context.Context, pool *pgxpool.Pool, items []content.ImportEntry) ([]content.ImportEntry, error) {
	existing := make(map[int]existingBundleEntry, len(items))
	targets := map[uuid.UUID]uuid.UUID{}
	for i, item := range items {
		in := item.Input
		var row existingBundleEntry
		err := pool.QueryRow(ctx, `SELECT id,translation_group,status,title,body,seo,published_at,publish_at,cover_media_id,excerpt,fields
			FROM entries WHERE type=$1 AND lang=$2 AND slug=$3`, in.Type, in.Lang, in.Slug).Scan(
			&row.id, &row.group, &row.status, &row.title, &row.body, &row.seo,
			&row.publishedAt, &row.publishAt, &row.cover, &row.excerpt, &row.fields)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		existing[i] = row
		if item.SourceID != uuid.Nil {
			targets[item.SourceID] = row.id
		}
	}
	for i := range items {
		if err := rewriteCustomFieldIDs(&items[i].Input, targets, model.KindReference); err != nil {
			in := items[i].Input
			return nil, fmt.Errorf("entry %s/%s/%s: %w", in.Type, in.Lang, in.Slug, err)
		}
	}

	missing := make([]content.ImportEntry, 0, len(items)-len(existing))
	for i, item := range items {
		row, ok := existing[i]
		if !ok {
			missing = append(missing, item)
			continue
		}
		if !sameBundleEntry(item, row) {
			in := item.Input
			return nil, fmt.Errorf("entry %s/%s/%s already exists in the target with different content", in.Type, in.Lang, in.Slug)
		}
	}
	return missing, nil
}

func sameBundleEntry(item content.ImportEntry, existing existingBundleEntry) bool {
	in := item.Input
	if in.TranslationGroup != nil && *in.TranslationGroup != existing.group {
		return false
	}
	status := item.Status
	if status == "" {
		status = "draft"
	}
	if status != existing.status || in.Title != existing.title || in.Excerpt == nil || *in.Excerpt != existing.excerpt {
		return false
	}
	if !equalJSON(in.Body, existing.body) || !equalJSON(in.SEO, existing.seo) || !sameBundleFields(in, existing.fields) {
		return false
	}
	if !sameUUIDValue(in.CoverMediaID.ID, existing.cover) {
		return false
	}
	if item.PublishedAt == nil && status == "published" {
		if existing.publishedAt == nil {
			return false
		}
	} else if !sameTimeValue(item.PublishedAt, existing.publishedAt) {
		return false
	}
	return sameTimeValue(in.PublishAt, existing.publishAt)
}

// sameBundleFields compares custom fields in the form the import stores them:
// values pass the field checks, defaults are filled, and a translation's
// shared fields it does not itself send are left to its source.
func sameBundleFields(in content.Input, storedRaw json.RawMessage) bool {
	typ, ok := content.DeclaredModel().Type(in.Type)
	if !ok {
		return false
	}
	sent, err := model.ParseValues(in.Fields)
	if err != nil {
		return false
	}
	checked, err := typ.Check(sent)
	if err != nil {
		return false
	}
	want := typ.Merge(nil, checked)
	if resolved, err := typ.Resolve(want); err == nil {
		want = resolved
	}
	stored, err := model.ParseValues(storedRaw)
	if err != nil {
		return false
	}
	for _, field := range typ.Fields {
		_, sentValue := sent[field.Key]
		if in.TranslationGroup != nil && !field.Translatable && !sentValue {
			continue
		}
		wantValue, wantOK := want[field.Key]
		gotValue, gotOK := stored[field.Key]
		if wantOK != gotOK || wantOK && !equalJSON(wantValue, gotValue) {
			return false
		}
	}
	return true
}

func equalJSON(a, b json.RawMessage) bool {
	var av, bv any
	return json.Unmarshal(a, &av) == nil && json.Unmarshal(b, &bv) == nil && reflect.DeepEqual(av, bv)
}

func sameUUIDValue(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameTimeValue(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

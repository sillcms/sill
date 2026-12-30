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
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/exports"
	"gocms/api/internal/media"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
)

// bundleImportLockKey names the session advisory lock a bundle import holds.
const bundleImportLockKey int64 = 0x73696c6c62756e // "sillbun"

var errBundleImportRunning = errors.New("another bundle import is running on this site; run this one again when it is done")

type plannedMedia struct {
	item      media.ImportItem
	file      exports.ManifestFile
	targetID  uuid.UUID
	targetKey string
	create    bool
	write     bool
}

func runVerifiedBundleImport(ctx context.Context, verified *verifiedBundle, pool *pgxpool.Pool, contentStore *content.Store, mediaStore *media.Store, driver storage.Creator, notifier deploy.PublicChangeNotifier, stdout, stderr io.Writer) error {
	// One import at a time, so that two never write the same file. All the
	// import's queries run on the lock's session: a pool of one connection has no
	// second one to give, and an import that lost its lock cannot commit.
	lock, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer db.CloseSession(lock)
	var locked bool
	if err := lock.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, bundleImportLockKey).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return errBundleImportRunning
	}
	if err := checkBundleLanguages(ctx, lock, verified); err != nil {
		return err
	}
	keys := make([]string, 0, len(verified.media))
	for _, file := range verified.media {
		keys = append(keys, file.item.StorageKey)
	}
	deletes, err := mediaStore.ImportDeletes(ctx, lock, keys)
	if err != nil {
		return fmt.Errorf("check target media: %w", err)
	}
	plan, err := planBundleMedia(ctx, lock, mediaStore, driver, verified.media)
	if err != nil {
		return err
	}
	mediaIDs := plannedMediaIDs(plan)
	shareImage, err := bundleSettingTarget(verified.defaultShareImageID, mediaIDs, "default_share_image_id")
	if err != nil {
		return err
	}
	siteIcon, err := bundleSettingTarget(verified.siteIconID, mediaIDs, "site_icon_id")
	if err != nil {
		return err
	}
	entries := append([]content.ImportEntry(nil), verified.entries...)
	if err := rewriteBundleEntryMedia(entries, plan, verified.siteURL); err != nil {
		return err
	}

	creates := []media.ImportItem{}
	created := map[uuid.UUID]bool{}
	writes := []plannedMedia{}
	for _, planned := range plan {
		if planned.create {
			creates = append(creates, planned.item)
			created[planned.targetID] = true
			if planned.write {
				writes = append(writes, planned)
			}
		}
	}
	missing, reused, err := entriesMissingFromTarget(ctx, lock, contentStore, entries, created)
	if err != nil {
		return err
	}
	settingsWrite := shareImage != nil || siteIcon != nil
	if len(creates) == 0 && len(missing) == 0 && !settingsWrite {
		return writef(stdout, "imported 0 entries and 0 media files\n")
	}

	// The files of a failed import stay: another import may already use them once
	// this one lost its lock, and the next run takes the ones it finds.
	var stored []string
	failed := func(err error) error {
		if len(stored) == 0 {
			return err
		}
		return errors.Join(err, writef(stderr, "%d new media files may be in storage already, public at these addresses; running the import again uses them:\n%s\n",
			len(stored), strings.Join(stored, "\n")))
	}
	for _, planned := range writes {
		upload, err := readBundleMedia(verified.source, planned.item.ID, planned.file, verified.maxUpload)
		if err != nil {
			return failed(err)
		}
		// Another import may own the key once the lock is gone, so PutNew never
		// replaces a file: the lock can also be lost while it runs.
		if err := lock.Ping(ctx); err != nil {
			return failed(fmt.Errorf("lost the bundle import lock: %w", err))
		}
		err = driver.PutNew(ctx, planned.targetKey, bytes.NewReader(upload.Data), upload.Size, upload.MIME)
		// A write that fails can have stored the file, unless another one was there.
		if !errors.Is(err, storage.ErrExists) {
			stored = append(stored, "/media/"+planned.targetKey)
		}
		if err != nil {
			return failed(fmt.Errorf("store media %s: %w", planned.item.ID, err))
		}
	}

	var dropped []string
	err = pgx.BeginFunc(ctx, lock, func(tx pgx.Tx) error {
		// Storing the files can take long. What the plan read before it must still
		// hold, and stay so until the commit. This lock holds the languages.
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return err
		}
		if err := checkBundleLanguages(ctx, tx, verified); err != nil {
			return err
		}
		if err := content.LockImportGroupsTx(ctx, tx, missing); err != nil {
			return err
		}
		if err := checkReusedBundleEntriesTx(ctx, tx, reused); err != nil {
			return err
		}
		currentShareImage, currentSiteIcon, err := lockBundleMediaSettingsTx(ctx, tx, settingsWrite)
		if err != nil {
			return err
		}
		if err := checkReusedBundleMediaTx(ctx, tx, plan); err != nil {
			return err
		}
		if len(creates) != 0 {
			if err := mediaStore.ImportRowsTx(ctx, tx, creates); err != nil {
				return fmt.Errorf("import media: %w", err)
			}
		}
		settingsChanged, err := writeBundleMediaSettingsTx(ctx, tx, shareImage, siteIcon, currentShareImage, currentSiteIcon)
		if err != nil {
			return fmt.Errorf("import media settings: %w", err)
		}
		if settingsChanged {
			if err := notifier.PublicContentChangedTx(ctx, tx, []string{"site"}, deploy.ChangeFor(ctx, "Imported site media settings")); err != nil {
				return fmt.Errorf("queue publish: %w", err)
			}
		}
		if len(missing) != 0 {
			var err error
			_, dropped, err = contentStore.ImportEntriesTx(ctx, tx, missing)
			if err != nil {
				return fmt.Errorf("import entries: %w", err)
			}
		}
		return checkImportedFilesTx(ctx, tx, mediaStore, creates, deletes)
	})
	if err != nil {
		return failed(err)
	}
	if err := reportImportWarnings(missing, dropped, stderr); err != nil {
		return err
	}
	return writef(stdout, "imported %d entries and %d media files\n", len(missing), len(creates))
}

// bundleSettingTarget follows a media setting to the id the file has in this
// library. The bundle's check has already ruled out a missing one.
func bundleSettingTarget(id *uuid.UUID, targets map[uuid.UUID]uuid.UUID, field string) (*uuid.UUID, error) {
	if id == nil {
		return nil, nil
	}
	target, ok := targets[*id]
	if !ok {
		return nil, fmt.Errorf("manifest %s names media %s that is not in the bundle", field, *id)
	}
	return &target, nil
}

// lockBundleMediaSettingsTx takes the settings row before the media rows, in
// the order a settings save takes them, and returns the values the import may
// replace.
func lockBundleMediaSettingsTx(ctx context.Context, tx pgx.Tx, write bool) (*uuid.UUID, *uuid.UUID, error) {
	if !write {
		return nil, nil, nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO site_settings (id) VALUES (true) ON CONFLICT (id) DO NOTHING`); err != nil {
		return nil, nil, err
	}
	var shareImage, siteIcon *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT seo_share_image_id, site_icon_id FROM site_settings WHERE id = true FOR UPDATE`).Scan(&shareImage, &siteIcon); err != nil {
		return nil, nil, err
	}
	return shareImage, siteIcon, nil
}

// writeBundleMediaSettingsTx writes the media settings a bundle carries. An
// empty one stays as the target has it: the import adds content rather than
// replacing the site. It reports whether a public value changed.
func writeBundleMediaSettingsTx(ctx context.Context, tx pgx.Tx, shareImage, siteIcon, currentShareImage, currentSiteIcon *uuid.UUID) (bool, error) {
	if shareImage == nil && siteIcon == nil {
		return false, nil
	}
	nextShareImage := currentShareImage
	if shareImage != nil {
		nextShareImage = shareImage
	}
	nextSiteIcon := currentSiteIcon
	if siteIcon != nil {
		nextSiteIcon = siteIcon
	}
	if sameUUID(nextShareImage, currentShareImage) && sameUUID(nextSiteIcon, currentSiteIcon) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE site_settings SET seo_share_image_id = $1, site_icon_id = $2, updated_at = now() WHERE id = true`, nextShareImage, nextSiteIcon); err != nil {
		return false, err
	}
	return true, nil
}

func sameUUID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func checkReusedBundleEntriesTx(ctx context.Context, tx pgx.Tx, reused []existingBundleEntry) error {
	versions := map[uuid.UUID]int{}
	ids := make([]uuid.UUID, 0, len(reused))
	for _, row := range reused {
		// The plan reads entry by entry, so it can meet one twice when it moves.
		if _, repeated := versions[row.id]; repeated {
			return entryChangedError(row.id)
		}
		versions[row.id] = row.version
		ids = append(ids, row.id)
	}
	rows, err := tx.Query(ctx, `SELECT id, version FROM entries WHERE id = ANY($1) ORDER BY id FOR KEY SHARE`, ids)
	if err != nil {
		return err
	}
	var id uuid.UUID
	var version int
	if _, err := pgx.ForEachRow(rows, []any{&id, &version}, func() error {
		if versions[id] == version {
			delete(versions, id)
		}
		return nil
	}); err != nil {
		return err
	}
	for id := range versions {
		return entryChangedError(id)
	}
	return nil
}

func entryChangedError(id uuid.UUID) error {
	return fmt.Errorf("entry %s changed or was deleted in the target site while the import ran; run it again", id)
}

func checkReusedBundleMediaTx(ctx context.Context, tx pgx.Tx, plan []plannedMedia) error {
	reused := make([]plannedMedia, 0, len(plan))
	for _, planned := range plan {
		if !planned.create {
			reused = append(reused, planned)
		}
	}
	slices.SortFunc(reused, func(a, b plannedMedia) int { return bytes.Compare(a.targetID[:], b.targetID[:]) })
	for _, planned := range reused {
		var key, hash, status string
		// Delete and Replace take FOR UPDATE, which FOR KEY SHARE conflicts with.
		err := tx.QueryRow(ctx, `SELECT storage_key,sha256,status FROM media WHERE id=$1 FOR KEY SHARE`, planned.targetID).
			Scan(&key, &hash, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("media %s changed or was deleted in the target library while the import ran; run it again", planned.targetID)
		}
		if err != nil {
			return err
		}
		if status != "live" || key != planned.targetKey || hash != planned.item.Upload.SHA256 {
			return fmt.Errorf("media %s changed or was deleted in the target library while the import ran; run it again", planned.targetID)
		}
	}
	return nil
}

// checkImportedFilesTx refuses to commit rows for files that a job not in deletes
// has removed or still can. Sill takes a stored file away only with such a job, so
// the files are not read again while the import holds its locks. A job that is
// queued and run between this check and the commit is not noticed.
func checkImportedFilesTx(ctx context.Context, tx pgx.Tx, store *media.Store, creates []media.ImportItem, deletes []int64) error {
	keys := make([]string, 0, len(creates))
	for _, item := range creates {
		keys = append(keys, item.StorageKey)
	}
	found, err := store.ImportDeletes(ctx, tx, keys)
	if err != nil {
		return fmt.Errorf("check target media: %w", err)
	}
	for _, id := range found {
		if !slices.Contains(deletes, id) {
			return errors.New("the site deleted a file with the same storage key as one of the bundle while the import ran; run the import again")
		}
	}
	return nil
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func checkBundleLanguages(ctx context.Context, q querier, verified *verifiedBundle) error {
	langs := map[string]bool{}
	defaultLang := ""
	rows, err := q.Query(ctx, `SELECT code, is_default FROM languages`)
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
	for _, entry := range verified.entries {
		in := entry.Input
		if !langs[in.Lang] {
			return fmt.Errorf("entry %s/%s/%s language %q is not configured", in.Type, in.Lang, in.Slug, in.Lang)
		}
	}
	for _, file := range verified.media {
		hasText := file.item.Alt != "" || file.item.Caption != "" || len(file.item.Texts) > 0
		if hasText && verified.defaultLang == "" {
			return fmt.Errorf("manifest.json does not name the language of the alt text and caption of media %s; export the bundle again", file.item.ID)
		}
		if hasText && verified.defaultLang != defaultLang {
			return fmt.Errorf("the bundle's default language is %q and this site's is %q, so the alt text and captions of its media would be stored in the wrong language; import it into a site with the same default language",
				verified.defaultLang, defaultLang)
		}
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

func planBundleMedia(ctx context.Context, conn *pgxpool.Conn, store *media.Store, driver storage.Driver, files []verifiedMedia) ([]plannedMedia, error) {
	ids := []uuid.UUID{}
	keys := []string{}
	for _, file := range files {
		ids = append(ids, file.item.ID)
		keys = append(keys, file.item.StorageKey)
	}
	var byID map[uuid.UUID]media.ExistingImportFile
	var byKey map[string]media.ExistingImportFile
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) (err error) {
		byID, byKey, err = store.ImportCandidatesTx(ctx, tx, ids, keys)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("check target media: %w", err)
	}
	plan := make([]plannedMedia, 0, len(files))
	for _, file := range files {
		item := file.item
		idHit, hasID := byID[item.ID]
		keyHit, hasKey := byKey[item.StorageKey]
		planned := plannedMedia{item: item, file: file.file, targetID: item.ID, targetKey: item.StorageKey}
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

func plannedMediaIDs(plan []plannedMedia) map[uuid.UUID]uuid.UUID {
	ids := make(map[uuid.UUID]uuid.UUID, len(plan))
	for _, planned := range plan {
		ids[planned.item.ID] = planned.targetID
	}
	return ids
}

func rewriteBundleEntryMedia(entries []content.ImportEntry, plan []plannedMedia, site string) error {
	ids := plannedMediaIDs(plan)
	keys := map[string]string{}
	for _, planned := range plan {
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
		in.Body = rewriteJSONMediaKeys(in.Body, keys, site)
		in.SEO = rewriteJSONMediaKeys(in.SEO, keys, site)
		if err := rewriteCustomFieldIDs(in, ids, model.KindMedia); err != nil {
			return fmt.Errorf("entry %s/%s/%s: %w", in.Type, in.Lang, in.Slug, err)
		}
	}
	return nil
}

func rewriteJSONMediaKeys(raw json.RawMessage, keys map[string]string, site string) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return raw
	}
	value, changed := rewriteJSONValueMediaKeys(value, keys, site)
	if !changed {
		return raw
	}
	out, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return out
}

func rewriteJSONValueMediaKeys(value any, keys map[string]string, site string) (any, bool) {
	changed := false
	switch value := value.(type) {
	case []any:
		for i := range value {
			rewritten, itemChanged := rewriteJSONValueMediaKeys(value[i], keys, site)
			value[i] = rewritten
			changed = changed || itemChanged
		}
	case map[string]any:
		for key, item := range value {
			if key == "src" || key == "href" || key == "url" || key == "og_image" {
				if raw, ok := item.(string); ok {
					if rewritten := rewriteMediaReference(raw, keys, site); rewritten != raw {
						value[key] = rewritten
						changed = true
					}
					continue
				}
			}
			rewritten, itemChanged := rewriteJSONValueMediaKeys(item, keys, site)
			value[key] = rewritten
			changed = changed || itemChanged
		}
	}
	return value, changed
}

// rewriteMediaReference points a link to media of site, the exporting site, at
// the key the file has here. The same path on another host is another file.
func rewriteMediaReference(raw string, keys map[string]string, site string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Path, "/media/") {
		return raw
	}
	if u.Host != "" {
		base, err := url.Parse(site)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" ||
			!strings.EqualFold(u.Hostname(), base.Hostname()) || effectivePort(u) != effectivePort(base) {
			return raw
		}
	}
	key := strings.TrimPrefix(u.Path, "/media/")
	target, ok := keys[key]
	if !ok {
		return raw
	}
	u.Scheme, u.Host, u.User, u.Opaque = "", "", nil, ""
	u.Path = "/media/" + target
	u.RawPath = ""
	return u.String()
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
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
	version     int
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

// entriesMissingFromTarget returns the items the target does not have yet, and
// the entries it holds. An item it holds with other content is an error. created names the media files
// this import still adds.
func entriesMissingFromTarget(ctx context.Context, conn *pgxpool.Conn, store *content.Store, items []content.ImportEntry, created map[uuid.UUID]bool) (missing []content.ImportEntry, reused []existingBundleEntry, err error) {
	existing := make(map[int]existingBundleEntry, len(items))
	targets := map[uuid.UUID]uuid.UUID{}
	for i, item := range items {
		in := item.Input
		var row existingBundleEntry
		err := conn.QueryRow(ctx, `SELECT id,translation_group,status,title,body,seo,published_at,publish_at,cover_media_id,excerpt,fields,version
			FROM entries WHERE type=$1 AND lang=$2 AND slug=$3`, in.Type, in.Lang, in.Slug).Scan(
			&row.id, &row.group, &row.status, &row.title, &row.body, &row.seo,
			&row.publishedAt, &row.publishAt, &row.cover, &row.excerpt, &row.fields, &row.version)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		existing[i] = row
		reused = append(reused, row)
		if item.SourceID != uuid.Nil {
			targets[item.SourceID] = row.id
		}
	}
	for i := range items {
		if err := rewriteCustomFieldIDs(&items[i].Input, targets, model.KindReference); err != nil {
			in := items[i].Input
			return nil, nil, fmt.Errorf("entry %s/%s/%s: %w", in.Type, in.Lang, in.Slug, err)
		}
	}

	missingTypes := map[uuid.UUID]string{}
	for i, item := range items {
		if _, ok := existing[i]; !ok {
			missing = append(missing, item)
			missingTypes[item.SourceID] = item.Input.Type
		}
	}
	for i, item := range items {
		row, ok := existing[i]
		if !ok || sameBundleEntry(item, row) {
			continue
		}
		// The import that created the entry may have left out links to what this
		// site lacks.
		in := item.Input
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) (err error) {
			item.Input, err = store.ImportedLinksTx(ctx, tx, in, created, missingTypes)
			return err
		})
		if err != nil {
			return nil, nil, fmt.Errorf("entry %s/%s/%s: %w", in.Type, in.Lang, in.Slug, err)
		}
		if !sameBundleEntry(item, row) {
			return nil, nil, fmt.Errorf("entry %s/%s/%s already exists in the target with different content", in.Type, in.Lang, in.Slug)
		}
	}
	return missing, reused, nil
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
	if in.FocusKeyword != nil && *in.FocusKeyword != content.FocusKeyword(existing.fields) {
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

// equalJSON compares numbers by their exact value, as PostgreSQL does: 1000
// equals 1e3, and integers above 2^53 stay distinct.
func equalJSON(a, b json.RawMessage) bool {
	av, aErr := exactJSON(a)
	bv, bErr := exactJSON(b)
	return aErr == nil && bErr == nil && reflect.DeepEqual(av, bv)
}

func exactJSON(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var exact func(any) any
	exact = func(value any) any {
		switch value := value.(type) {
		case json.Number:
			return json.Number(jsonbForm(json.RawMessage(value)))
		case []any:
			for i := range value {
				value[i] = exact(value[i])
			}
		case map[string]any:
			for key := range value {
				value[key] = exact(value[key])
			}
		}
		return value
	}
	return exact(value), nil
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

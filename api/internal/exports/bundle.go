package exports

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/model"
)

// Manifest is manifest.json, the last file in an export zip. It lists every
// other file with its size and SHA-256, so an importer can check the zip
// without this site.
type Manifest struct {
	Format    string    `json:"format"`
	CreatedAt time.Time `json:"created_at"`
	// SiteURL is the exporting site's address: an absolute link to its host is
	// a link to its own media.
	SiteURL string `json:"site_url"`
	// DefaultLang is the language of the alt text and captions that
	// media.jsonl holds outside translations.
	DefaultLang string `json:"default_lang"`
	// The media settings point at files in the zip; an import follows them to
	// the id the same file has in the target library.
	DefaultShareImageID *uuid.UUID     `json:"default_share_image_id,omitempty"`
	SiteIconID          *uuid.UUID     `json:"site_icon_id,omitempty"`
	Entries             int            `json:"entries"`
	Files               []ManifestFile `json:"files"`
}

type ManifestFile struct {
	Path    string     `json:"path"`
	Size    int64      `json:"size"`
	SHA256  string     `json:"sha256"`
	MediaID *uuid.UUID `json:"media_id,omitempty"`
}

// mediaDir holds the media files in an export zip, under their storage keys.
const mediaDir = "media/"

type byteCount int64

func (c *byteCount) Write(p []byte) (int, error) {
	*c += byteCount(len(p))
	return len(p), nil
}

// writeBundle writes a zip a re-import can use without this site: the
// entries (export.xml for wxr, entries.jsonl and media.jsonl for json), the
// media files those entries use, and manifest.json. Each file streams from
// storage into the zip in turn.
func (w *Worker) writeBundle(ctx context.Context, out io.Writer, format string, f Filters, keep func(content.Entry) bool, progress func(int) error) (int, error) {
	shareImage, siteIcon, err := w.mediaSettings(ctx)
	if err != nil {
		return 0, err
	}
	used, err := w.usedMedia(ctx, keep, shareImage, siteIcon)
	if err != nil {
		return 0, err
	}
	zw := zip.NewWriter(out)
	manifest := Manifest{Format: format, CreatedAt: time.Now().UTC(), SiteURL: w.siteURL, DefaultShareImageID: shareImage, SiteIconID: siteIcon, Files: []ManifestFile{}}
	if err := w.pool.QueryRow(ctx, `SELECT code FROM languages WHERE is_default`).Scan(&manifest.DefaultLang); err != nil {
		return 0, fmt.Errorf("read the default language: %w", err)
	}
	add := func(name string, method uint16, mediaID *uuid.UUID, write func(io.Writer) error) error {
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: manifest.CreatedAt})
		if err != nil {
			return err
		}
		sum := sha256.New()
		var size byteCount
		if err := write(io.MultiWriter(fw, sum, &size)); err != nil {
			return err
		}
		manifest.Files = append(manifest.Files, ManifestFile{Path: name, Size: int64(size), SHA256: hex.EncodeToString(sum.Sum(nil)), MediaID: mediaID})
		return nil
	}
	if format == "wxr" {
		err = add("export.xml", zip.Deflate, nil, func(fw io.Writer) (err error) {
			manifest.Entries, err = w.writeWXR(ctx, fw, f, keep, used, progress)
			return err
		})
	} else {
		err = add("entries.jsonl", zip.Deflate, nil, func(fw io.Writer) (err error) {
			manifest.Entries, err = w.content.ExportJSONL(ctx, "", fw, keep, progress)
			return err
		})
		if err == nil {
			var bundleMedia []media.BundleMedia
			bundleMedia, err = w.bundleMedia(ctx, used)
			if err == nil {
				err = add("media.jsonl", zip.Deflate, nil, func(fw io.Writer) error {
					encoder := json.NewEncoder(fw)
					for _, m := range bundleMedia {
						if err := encoder.Encode(m); err != nil {
							return err
						}
					}
					return nil
				})
			}
		}
	}
	if err != nil {
		return 0, err
	}
	for _, m := range used {
		// Media files are already compressed, so they are stored as they are.
		if err := add(mediaDir+m.StorageKey, zip.Store, &m.ID, func(fw io.Writer) error {
			return w.copyMedia(ctx, fw, m.StorageKey)
		}); err != nil {
			return 0, err
		}
	}
	fw, err := zw.Create("manifest.json")
	if err != nil {
		return 0, err
	}
	encoder := json.NewEncoder(fw)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(manifest); err != nil {
		return 0, err
	}
	return manifest.Entries, zw.Close()
}

// copyMedia copies one stored file. A key that is not a plain relative path
// would let an unzip write outside its folder, so it fails the export.
func (w *Worker) copyMedia(ctx context.Context, out io.Writer, key string) error {
	if !fs.ValidPath(key) || key == "." {
		return stageError{"could not read a media file", fmt.Errorf("storage key %q is not a relative path", key)}
	}
	r, err := w.driver.Open(ctx, key)
	if err != nil {
		return stageError{"could not read a media file", fmt.Errorf("open %s: %w", key, err)}
	}
	defer func() { _ = r.Close() }()
	if _, err := io.Copy(out, r); err != nil {
		return stageError{"could not read a media file", fmt.Errorf("copy %s: %w", key, err)}
	}
	return nil
}

// mediaSettings returns the media the site's settings choose, or nil for a
// setting nobody has set.
func (w *Worker) mediaSettings(ctx context.Context) (*uuid.UUID, *uuid.UUID, error) {
	var shareImage, siteIcon *uuid.UUID
	err := w.pool.QueryRow(ctx, `SELECT seo_share_image_id, site_icon_id FROM site_settings`).Scan(&shareImage, &siteIcon)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	return shareImage, siteIcon, err
}

// usedMedia returns the live media the exported entries and the site's media
// settings show: covers, images and galleries in bodies, custom media fields,
// SEO share images, the default share image and the site icon, oldest first.
func (w *Worker) usedMedia(ctx context.Context, keep func(content.Entry) bool, shareImage, siteIcon *uuid.UUID) ([]media.Item, error) {
	ids := map[uuid.UUID]bool{}
	for _, id := range []*uuid.UUID{shareImage, siteIcon} {
		if id != nil {
			ids[*id] = true
		}
	}
	keys := map[string]bool{}
	err := w.eachPage(ctx, func(batch []content.Entry) error {
		for _, e := range batch {
			if !keep(e) {
				continue
			}
			if e.CoverMediaID != nil {
				ids[*e.CoverMediaID] = true
			}
			for _, id := range w.content.MediaFieldIDs(e) {
				ids[id] = true
			}
			for _, k := range mediaKeys(e, w.siteURL) {
				keys[k] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	idList := make([]uuid.UUID, 0, len(ids))
	for id := range ids {
		idList = append(idList, id)
	}
	keyList := make([]string, 0, len(keys))
	for k := range keys {
		keyList = append(keyList, k)
	}
	rows, err := w.pool.Query(ctx, `SELECT id, storage_key, filename, mime, size, width, height, alt, caption, sha256,
		uploaded_by, created_at, folder_id, focal_x, focal_y FROM media
		WHERE status = 'live' AND (id = ANY($1) OR storage_key = ANY($2)) ORDER BY created_at, id`, idList, keyList)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (media.Item, error) {
		var m media.Item
		err := row.Scan(&m.ID, &m.StorageKey, &m.Filename, &m.MIME, &m.Size, &m.Width, &m.Height, &m.Alt, &m.Caption,
			&m.SHA256, &m.UploadedBy, &m.CreatedAt, &m.FolderID, &m.FocalX, &m.FocalY)
		m.URL = "/media/" + m.StorageKey
		return m, err
	})
}

// bundleMedia is the media.jsonl form of the used files, including their
// non-default-language alt text and captions. Default-language text stays in
// alt and caption, as the media row holds it.
func (w *Worker) bundleMedia(ctx context.Context, used []media.Item) ([]media.BundleMedia, error) {
	out := make([]media.BundleMedia, 0, len(used))
	if len(used) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(used))
	for _, m := range used {
		ids = append(ids, m.ID)
	}
	texts := map[uuid.UUID][]media.ImportText{}
	rows, err := w.pool.Query(ctx, `SELECT mt.media_id, mt.lang, mt.alt, mt.caption
		FROM media_translations mt JOIN languages l ON l.code = mt.lang
		WHERE mt.media_id = ANY($1) AND NOT l.is_default ORDER BY mt.lang`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var text media.ImportText
		if err := rows.Scan(&id, &text.Lang, &text.Alt, &text.Caption); err != nil {
			return nil, err
		}
		texts[id] = append(texts[id], text)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, m := range used {
		out = append(out, media.BundleMedia{
			ID: m.ID, StorageKey: m.StorageKey, Filename: m.Filename, MIME: m.MIME, Size: m.Size,
			Width: m.Width, Height: m.Height, Alt: m.Alt, Caption: m.Caption, SHA256: m.SHA256,
			UploadedBy: m.UploadedBy, CreatedAt: m.CreatedAt, FolderID: m.FolderID,
			FocalX: m.FocalX, FocalY: m.FocalY, URL: m.URL, Texts: texts[m.ID],
		})
	}
	return out, nil
}

// mediaKeys returns the storage keys of the site media an entry embeds or
// links to: images anywhere in its body, link-bearing body fields, and the SEO
// share image.
func mediaKeys(e content.Entry, site string) []string {
	keys := mediaKeysInJSON(e.Body, site, false)
	var seo seoFields
	if err := json.Unmarshal(content.CheckedSEO(e.SEO), &seo); err == nil {
		if key, ok := mediaReferenceKey(seo.OGImage, site); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// mediaKeysInJSON finds media references under the exact lowercase keys the
// body schema uses. It walks nested sections rather than naming each section
// shape, so a card, hero image or logo is found wherever the shape nests it.
// srcOnly narrows the scan to image objects for library-text resolution;
// otherwise href and url values count too, since they can link a PDF.
func mediaKeysInJSON(raw json.RawMessage, site string, srcOnly bool) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil
	}
	var keys []string
	add := func(raw string) {
		if key, ok := mediaReferenceKey(raw, site); ok {
			keys = append(keys, key)
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			if src, ok := v["src"].(string); ok {
				add(src)
			}
			if !srcOnly {
				for _, key := range []string{"href", "url"} {
					if raw, ok := v[key].(string); ok {
						add(raw)
					}
				}
			}
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(value)
	return keys
}

func mediaReferenceKey(raw, site string) (string, bool) {
	if key, ok := strings.CutPrefix(raw, "/media/"); ok {
		return cleanMediaKey(key)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return "", false
	}
	base, err := url.Parse(site)
	if err != nil || !strings.EqualFold(u.Host, base.Host) {
		return "", false
	}
	key, ok := strings.CutPrefix(u.Path, "/media/")
	if !ok {
		return "", false
	}
	return cleanMediaKey(key)
}

func cleanMediaKey(key string) (string, bool) {
	if i := strings.IndexAny(key, "?#"); i >= 0 {
		key = key[:i]
	}
	return key, key != ""
}

// eachPage calls fn with every entry, a page at a time in id order.
func (w *Worker) eachPage(ctx context.Context, fn func([]content.Entry) error) error {
	for after := uuid.Nil; ; {
		batch, err := w.content.ExportPage(ctx, "", after, 100)
		if err != nil {
			return err
		}
		if err := fn(batch); err != nil {
			return err
		}
		if len(batch) < 100 {
			return nil
		}
		after = batch[len(batch)-1].ID
	}
}

// writeWXR writes the attachments first, so an entry's cover can point at
// its attachment's post id.
func (w *Worker) writeWXR(ctx context.Context, out io.Writer, f Filters, keep func(content.Entry) bool, attachments []media.Item, progress func(int) error) (int, error) {
	site := wxrSite{url: w.siteURL}
	var err error
	if site.loc, err = w.siteLocation(ctx); err != nil {
		return 0, err
	}
	defaultLangs, err := w.defaultLanguages(ctx)
	if err != nil {
		return 0, err
	}
	authors, err := w.wxrAuthors(ctx, f)
	if err != nil {
		return 0, err
	}
	terms, err := w.wxrTerms(ctx, f)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriter(out)
	if _, err := bw.WriteString(wxrHeader(site, authors, orderTerms(terms))); err != nil {
		return 0, err
	}
	postID := 0
	attachmentIDs := map[uuid.UUID]int{}
	for _, m := range attachments {
		postID++
		attachmentIDs[m.ID] = postID
		if _, err := bw.WriteString(wxrAttachment(site, m, postID)); err != nil {
			return 0, err
		}
	}
	written := 0
	err = w.eachPage(ctx, func(batch []content.Entry) error {
		kept := make([]content.Entry, 0, len(batch))
		ids := make([]uuid.UUID, 0, len(batch))
		for _, e := range batch {
			if keep(e) {
				kept = append(kept, e)
				ids = append(ids, e.ID)
			}
		}
		termsOf, err := w.entryTerms(ctx, ids)
		if err != nil {
			return err
		}
		mediaTexts, err := w.entryMediaTexts(ctx, kept, defaultLangs)
		if err != nil {
			return err
		}
		for _, e := range kept {
			postID++
			thumbnail := 0
			if e.CoverMediaID != nil {
				thumbnail = attachmentIDs[*e.CoverMediaID]
			}
			e.Body = resolveBodyMediaText(e.Body, mediaTexts[e.Lang], w.siteURL)
			if _, err := bw.WriteString(wxrEntry(site, e, postID, termsOf[e.ID], thumbnail)); err != nil {
				return err
			}
			written++
		}
		return progress(written)
	})
	if err != nil {
		return written, err
	}
	if _, err := bw.WriteString(wxrFooter); err != nil {
		return written, err
	}
	return written, bw.Flush()
}

// siteLocation is the site's time zone, which WordPress's local post dates
// use.
func (w *Worker) siteLocation(ctx context.Context) (*time.Location, error) {
	var name string
	err := w.pool.QueryRow(ctx, `SELECT timezone FROM site_settings`).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.UTC, nil
	}
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("site time zone %q: %w", name, err)
	}
	return loc, nil
}

func (w *Worker) wxrAuthors(ctx context.Context, f Filters) ([]wxrAuthor, error) {
	rows, err := w.pool.Query(ctx, `SELECT id, CASE WHEN display_name <> '' THEN display_name ELSE name END FROM users
		WHERE id IN (SELECT author_id FROM entries WHERE `+matchSQL+`) ORDER BY name, id`,
		f.IncludeDrafts, f.Types, f.Langs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[wxrAuthor])
}

// wxrTerms returns the terms the exported entries carry and all their
// parents, so a child never loses its place in the tree. A taxonomy that is not
// nested has no parents, whatever is stored.
func (w *Worker) wxrTerms(ctx context.Context, f Filters) ([]wxrTerm, error) {
	m := w.content.Model()
	rows, err := w.pool.Query(ctx, `WITH RECURSIVE shown AS (
			SELECT id, CASE WHEN taxonomy = ANY($5) THEN parent_id END AS parent_id, taxonomy, slug, name, description FROM terms
		), used AS (
			SELECT id, parent_id FROM shown WHERE id IN (SELECT et.term_id FROM entry_terms et
				JOIN terms t ON t.id = et.term_id
				JOIN (SELECT id, type FROM entries WHERE `+matchSQL+`) e ON e.id = et.entry_id
				WHERE `+model.TermCounts("t.taxonomy", "e.type", "$4")+`)
			UNION
			SELECT t.id, t.parent_id FROM shown t JOIN used u ON t.id = u.parent_id
		)
		SELECT id, parent_id, taxonomy, slug, name, description FROM shown
		WHERE id IN (SELECT id FROM used) ORDER BY taxonomy, slug, id`,
		f.IncludeDrafts, f.Types, f.Langs, m.TaxonomyTypes(), m.NestedTaxonomyKeys())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[wxrTerm])
}

// entryTerms returns the terms of each entry in ids.
func (w *Worker) entryTerms(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]wxrTerm, error) {
	rows, err := w.pool.Query(ctx, `SELECT et.entry_id, t.id, t.parent_id, t.taxonomy, t.slug, t.name, t.description
		FROM entry_terms et JOIN terms t ON t.id = et.term_id JOIN entries e ON e.id = et.entry_id
		WHERE et.entry_id = ANY($1) AND `+model.TermCounts("t.taxonomy", "e.type", "$2")+`
		ORDER BY t.taxonomy, t.slug`, ids, w.content.Model().TaxonomyTypes())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]wxrTerm{}
	for rows.Next() {
		var entryID uuid.UUID
		var t wxrTerm
		if err := rows.Scan(&entryID, &t.ID, &t.ParentID, &t.Taxonomy, &t.Slug, &t.Name, &t.Description); err != nil {
			return nil, err
		}
		out[entryID] = append(out[entryID], t)
	}
	return out, rows.Err()
}

package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/mail"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/gutenberg"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/storage"
	termspkg "gocms/api/internal/terms"
)

// ExecuteWorker imports one scanned WXR file. Every object commits with its
// checkpoint and WordPress-ID map target in one transaction, so a retry can
// continue at the checkpoint and an independent retry can never create the
// object a second time.
type ExecuteWorker struct {
	river.WorkerDefaults[ExecuteArgs]
	pool          *pgxpool.Pool
	driver        storage.Driver
	auth          *auth.Store
	content       *content.Store
	terms         *termspkg.Store
	menus         *menus.Store
	media         *media.Store
	mediaMaxBytes int64
	fetcher       *mediaFetcher
}

func NewExecuteWorker(pool *pgxpool.Pool, driver storage.Driver, authStore *auth.Store, contentStore *content.Store, termStore *termspkg.Store, menuStore *menus.Store, mediaStore *media.Store, mediaMaxBytes int64) *ExecuteWorker {
	if mediaMaxBytes <= 0 {
		mediaMaxBytes = 10 << 20
	}
	return &ExecuteWorker{pool: pool, driver: driver, auth: authStore, content: contentStore, terms: termStore, menus: menuStore, media: mediaStore, mediaMaxBytes: mediaMaxBytes, fetcher: newMediaFetcher()}
}

func (w *ExecuteWorker) Timeout(*river.Job[ExecuteArgs]) time.Duration { return 30 * time.Minute }

type wxrImportDocument struct {
	authors []map[string]string
	terms   []wxrTermDefinition
	items   []wxrItem
}

type wxrTermDefinition struct {
	legacy string
	flat   map[string]string
}

type importAuthor struct {
	sourceID string
	login    string
	email    string
	name     string
}

type importTerm struct {
	kind           string
	sourceID       string
	nicename       string
	name           string
	description    string
	parentNicename string
}

type importUnit struct {
	phase  string
	author *importAuthor
	term   *importTerm
	item   *wxrItem
	menu   *importMenu
}

type importMediaTarget struct {
	id     uuid.UUID
	src    string
	width  int
	height int
	mime   string
}

type importReferences struct {
	lang             string
	authorLogins     map[string]string
	authorTargets    map[string]uuid.UUID
	termKeys         map[string]string
	termTargets      map[string]uuid.UUID
	entryTargets     map[string]uuid.UUID
	mediaTargets     map[string]importMediaTarget
	mediaSourceByURL map[string]string
	uploadedBy       *uuid.UUID
}

type executeState struct {
	done   int
	report ImportReport
}

func (w *ExecuteWorker) Work(ctx context.Context, job *river.Job[ExecuteArgs]) error {
	var storageKey, sourceRef string
	var createdBy *uuid.UUID
	err := w.pool.QueryRow(ctx, `UPDATE wordpress_import_runs
		SET status = 'running', started_at = coalesce(started_at, now()), error = ''
		WHERE id = $1 AND mode = 'import' AND status <> 'succeeded'
		RETURNING storage_key, source_ref, created_by`, job.Args.RunID).Scan(&storageKey, &sourceRef, &createdBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	notifyImport(ctx, w.pool, job.Args.RunID, "running")
	file, err := w.driver.Open(ctx, storageKey)
	if err != nil {
		return w.fail(ctx, job, stageError{"could not open the uploaded file", err})
	}
	doc, parseErr := parseWXRImportDocument(file)
	_ = file.Close()
	if parseErr != nil {
		return w.fail(ctx, job, stageError{"could not parse the export file", parseErr})
	}
	langs, err := redirects.ActiveLanguages(ctx, w.pool)
	if err != nil {
		return w.fail(ctx, job, stageError{"could not read the site languages", err})
	}
	lang := ""
	for _, l := range langs {
		if l.IsDefault {
			lang = l.Code
			break
		}
	}
	if lang == "" && len(langs) != 0 {
		lang = langs[0].Code
	}
	if lang == "" {
		return w.fail(ctx, job, stageError{"could not read the site languages", errors.New("no active language")})
	}
	units, refs := prepareImportUnits(doc, lang)
	refs.uploadedBy = createdBy
	state, err := w.loadExecuteCheckpoint(ctx, job.Args.RunID)
	if err != nil {
		return w.fail(ctx, job, stageError{"could not load the import checkpoint", err})
	}
	if err := w.hydrateImportTargets(ctx, sourceRef, refs); err != nil {
		return w.fail(ctx, job, stageError{"could not load the WordPress-ID map", err})
	}
	for i, unit := range units {
		if i < state.done {
			continue
		}
		var mediaResult *mediaUnitResult
		if unit.phase == "media" {
			mediaResult, err = w.prepareMediaUnit(ctx, sourceRef, unit.item, refs)
			if err != nil {
				return w.fail(ctx, job, stageError{"could not import the export file", err})
			}
		}
		err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
			var err error
			if unit.phase == "media" {
				err = w.commitMediaUnit(ctx, tx, job.Args.RunID, sourceRef, unit.item, mediaResult, state, refs)
			} else {
				err = w.processUnit(ctx, tx, job.Args.RunID, sourceRef, unit, state, refs)
			}
			if err != nil {
				return err
			}
			state.done = i + 1
			return saveExecuteCheckpointTx(ctx, tx, job.Args.RunID, unit.phase, state)
		})
		if err != nil {
			return w.fail(ctx, job, stageError{"could not import the export file", err})
		}
	}
	state.report.ObjectsSkipped = skippedImportObjects(doc)
	mediaIDs := map[string]bool{}
	for i := range doc.items {
		if importableWXRMedia(&doc.items[i]) {
			mediaIDs[doc.items[i].fields["post_id"]] = true
		}
	}
	mediaErrors, err := loadMediaErrors(ctx, w.pool, sourceRef, mediaIDs)
	if err != nil {
		return w.fail(ctx, job, stageError{"could not record the import report", err})
	}
	state.report.MediaErrors = mediaErrors
	report, err := json.Marshal(state.report)
	if err != nil {
		return w.fail(ctx, job, stageError{"could not record the import report", err})
	}
	if _, err := w.pool.Exec(ctx, `UPDATE wordpress_import_runs
		SET status = 'succeeded', report = $2, error = '', finished_at = now()
		WHERE id = $1`, job.Args.RunID, report); err != nil {
		return w.fail(ctx, job, stageError{"could not record the import report", err})
	}
	notifyImport(ctx, w.pool, job.Args.RunID, "succeeded")
	return nil
}

// hydrateImportTargets restores the in-memory author, term, media and entry
// references a resumed run needs for entries and menus after its checkpoint. The
// checkpoint skips the objects already committed, so their processing
// functions never run again.
func (w *ExecuteWorker) hydrateImportTargets(ctx context.Context, sourceRef string, refs *importReferences) error {
	rows, err := w.pool.Query(ctx, `SELECT m.kind, m.source_id, m.target_id, media.storage_key, media.width, media.height, media.mime
		FROM wordpress_import_map m LEFT JOIN media ON media.id = m.target_id
		WHERE m.source_ref = $1 AND m.kind IN ('author', 'term', 'post', 'page', 'media') AND m.target_id IS NOT NULL`, sourceRef)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, sourceID string
		var targetID uuid.UUID
		var storageKey, mime *string
		var width, height *int
		if err := rows.Scan(&kind, &sourceID, &targetID, &storageKey, &width, &height, &mime); err != nil {
			return err
		}
		switch kind {
		case "author":
			refs.authorTargets[sourceID] = targetID
		case "term":
			if key, ok := refs.termKeys[sourceID]; ok {
				refs.termTargets[key] = targetID
			}
		case "post", "page":
			refs.entryTargets[entryRefKey(kind, sourceID)] = targetID
		case "media":
			if storageKey != nil {
				target := importMediaTarget{id: targetID, src: "/media/" + *storageKey}
				if mime != nil {
					target.mime = *mime
				}
				if width != nil && height != nil {
					target.width, target.height = *width, *height
				}
				refs.mediaTargets[sourceID] = target
			}
		}
	}
	return rows.Err()
}

func (w *ExecuteWorker) loadExecuteCheckpoint(ctx context.Context, runID uuid.UUID) (*executeState, error) {
	state := &executeState{report: ImportReport{AccountFollowUp: []AccountFollowUp{}, MediaErrors: []MediaItemError{}, MenuErrors: []MenuError{}, MenuItemErrors: []MenuItemError{}}}
	var raw []byte
	err := w.pool.QueryRow(ctx, `SELECT elements_done, state FROM wordpress_import_checkpoints WHERE run_id = $1`, runID).
		Scan(&state.done, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &state.report); err != nil {
			return nil, err
		}
	}
	if state.report.AccountFollowUp == nil {
		state.report.AccountFollowUp = []AccountFollowUp{}
	}
	if state.report.MediaErrors == nil {
		state.report.MediaErrors = []MediaItemError{}
	}
	if state.report.MenuErrors == nil {
		state.report.MenuErrors = []MenuError{}
	}
	if state.report.MenuItemErrors == nil {
		state.report.MenuItemErrors = []MenuItemError{}
	}
	return state, nil
}

// saveExecuteCheckpointTx stores only the report in state; the checkpoint
// row's elements_done is the authoritative position in the deterministic
// author/term/media/entry/menu order.
func saveExecuteCheckpointTx(ctx context.Context, tx pgx.Tx, runID uuid.UUID, phase string, state *executeState) error {
	raw, err := json.Marshal(state.report)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO wordpress_import_checkpoints (run_id, phase, offset_bytes, elements_done, state)
		VALUES ($1, $2, 0, $3, $4)
		ON CONFLICT (run_id) DO UPDATE
		SET phase = EXCLUDED.phase, elements_done = EXCLUDED.elements_done,
			state = EXCLUDED.state, updated_at = now()
		WHERE wordpress_import_checkpoints.elements_done <= EXCLUDED.elements_done`,
		runID, phase, state.done, raw)
	return err
}

func (w *ExecuteWorker) fail(ctx context.Context, job *river.Job[ExecuteArgs], err error) error {
	reason := "import failed"
	var stage stageError
	if errors.As(err, &stage) {
		reason = stage.reason
	}
	if _, dbErr := w.pool.Exec(ctx, `UPDATE wordpress_import_runs
		SET status = 'failed', error = $2, finished_at = now()
		WHERE id = $1`, job.Args.RunID, reason); dbErr != nil {
		return errors.Join(err, dbErr)
	}
	notifyImport(context.WithoutCancel(ctx), w.pool, job.Args.RunID, "failed")
	return err
}

// parseWXRImportDocument keeps the object representations the import needs.
// Unlike the scan it does not stream the work itself: object writes are
// checkpointed one at a time, while parsing the already validated file again
// is deterministic and bounded by the upload's size cap.
func parseWXRImportDocument(r io.Reader) (wxrImportDocument, error) {
	var doc wxrImportDocument
	p := &wxrParser{dec: xml.NewDecoder(r), fullText: true}
	if err := p.enterChannel(); err != nil {
		return doc, err
	}
	for {
		tok, err := p.token()
		if errors.Is(err, io.EOF) {
			return doc, nil
		}
		if err != nil {
			return doc, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch {
		case se.Name.Local == "item":
			item, err := p.readWXRItem()
			if err != nil {
				return doc, err
			}
			// Scan counts comments and page-builder metadata. The content import
			// needs only the attachment and menu keys, so keeping the rest would only
			// multiply parse memory.
			item.meta = importMeta(item.meta)
			item.comments = nil
			doc.items = append(doc.items, item)
		case se.Name.Local == "author" && isWP(se.Name.Space):
			flat, err := p.readFlat()
			if err != nil {
				return doc, err
			}
			doc.authors = append(doc.authors, flat)
		case se.Name.Local == "category" && isWP(se.Name.Space):
			flat, err := p.readFlat()
			if err != nil {
				return doc, err
			}
			doc.terms = append(doc.terms, wxrTermDefinition{legacy: "category", flat: flat})
		case se.Name.Local == "tag" && isWP(se.Name.Space):
			flat, err := p.readFlat()
			if err != nil {
				return doc, err
			}
			doc.terms = append(doc.terms, wxrTermDefinition{legacy: "tag", flat: flat})
		case se.Name.Local == "term" && isWP(se.Name.Space):
			flat, err := p.readFlat()
			if err != nil {
				return doc, err
			}
			doc.terms = append(doc.terms, wxrTermDefinition{flat: flat})
		default:
			if err := p.skipElement(); err != nil {
				return doc, err
			}
		}
	}
}

func importMeta(meta map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range meta {
		if value == "" {
			continue
		}
		if key == "_thumbnail_id" || key == "_wp_attachment_image_alt" || strings.HasPrefix(key, "_menu_item_") {
			out[key] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func prepareImportUnits(doc wxrImportDocument, lang string) ([]importUnit, *importReferences) {
	refs := &importReferences{
		lang:             lang,
		authorLogins:     map[string]string{},
		authorTargets:    map[string]uuid.UUID{},
		termKeys:         map[string]string{},
		termTargets:      map[string]uuid.UUID{},
		entryTargets:     map[string]uuid.UUID{},
		mediaTargets:     map[string]importMediaTarget{},
		mediaSourceByURL: map[string]string{},
	}
	authors := []importAuthor{}
	seenAuthors := map[string]bool{}
	for _, flat := range doc.authors {
		a := importAuthor{
			sourceID: flat["author_id"],
			login:    flat["author_login"],
			email:    strings.ToLower(strings.TrimSpace(flat["author_email"])),
			name:     strings.TrimSpace(flat["author_display_name"]),
		}
		if a.sourceID == "" {
			a.sourceID = a.login
		}
		if a.sourceID == "" || seenAuthors[a.sourceID] {
			continue
		}
		if a.name == "" {
			a.name = a.login
		}
		if a.name == "" {
			a.name = a.email
		}
		seenAuthors[a.sourceID] = true
		if a.login != "" {
			refs.authorLogins[a.login] = a.sourceID
		}
		authors = append(authors, a)
	}

	terms := []importTerm{}
	seenTerms := map[string]bool{}
	addTerm := func(t importTerm) {
		if t.nicename == "" {
			t.nicename = importSlug(t.name, "term")
		}
		if t.name == "" {
			t.name = t.nicename
		}
		if t.sourceID == "" {
			t.sourceID = t.nicename
		}
		key := termRefKey(t.kind, t.nicename)
		if seenTerms[key] {
			return
		}
		seenTerms[key] = true
		terms = append(terms, t)
	}
	for _, def := range doc.terms {
		var t importTerm
		switch def.legacy {
		case "category":
			t = importTerm{kind: "category", sourceID: def.flat["term_id"], nicename: def.flat["category_nicename"], name: def.flat["cat_name"], parentNicename: def.flat["category_parent"]}
		case "tag":
			t = importTerm{kind: "tag", sourceID: def.flat["term_id"], nicename: def.flat["tag_slug"], name: def.flat["tag_name"], description: def.flat["tag_description"]}
		default:
			if def.flat["term_taxonomy"] != "category" && def.flat["term_taxonomy"] != "post_tag" {
				continue
			}
			kind := def.flat["term_taxonomy"]
			if kind == "post_tag" {
				kind = "tag"
			}
			t = importTerm{kind: kind, sourceID: def.flat["term_id"], nicename: def.flat["term_slug"], name: def.flat["term_name"], description: def.flat["term_description"], parentNicename: def.flat["term_parent"]}
		}
		addTerm(t)
	}
	// An item can reference a term whose definition the export omitted. The
	// reference still has enough stable identity (its nicename) to create the
	// term rather than silently dropping the relationship.
	for i := range doc.items {
		if !importableWXRItem(&doc.items[i]) {
			continue
		}
		for _, ref := range doc.items[i].terms {
			kind := termRefKind(ref)
			if kind == "" {
				continue
			}
			nicename := ref.Nicename
			if nicename == "" {
				nicename = importSlug(ref.Name, "term")
			}
			addTerm(importTerm{kind: kind, nicename: nicename, name: ref.Name})
		}
	}
	terms = orderImportTerms(terms)
	for _, t := range terms {
		refs.termKeys[wordpressTermSourceID(t.kind, t.sourceID)] = termRefKey(t.kind, t.nicename)
	}

	units := []importUnit{}
	for i := range authors {
		units = append(units, importUnit{phase: "authors", author: &authors[i]})
	}
	for i := range terms {
		units = append(units, importUnit{phase: "terms", term: &terms[i]})
	}
	for i := range doc.items {
		if !importableWXRMedia(&doc.items[i]) {
			continue
		}
		sourceID := doc.items[i].fields["post_id"]
		key := canonicalMediaURL(doc.items[i].fields["attachment_url"])
		if key != "" {
			if _, exists := refs.mediaSourceByURL[key]; !exists {
				refs.mediaSourceByURL[key] = sourceID
			}
		}
		units = append(units, importUnit{phase: "media", item: &doc.items[i]})
	}
	for i := range doc.items {
		if importableWXRItem(&doc.items[i]) {
			units = append(units, importUnit{phase: "entries", item: &doc.items[i]})
		}
	}
	importMenus := collectImportMenus(doc)
	for i := range importMenus {
		units = append(units, importUnit{phase: "menus", menu: &importMenus[i]})
	}
	return units, refs
}

func orderImportTerms(in []importTerm) []importTerm {
	index := make(map[string]int, len(in))
	for i := range in {
		index[termRefKey(in[i].kind, in[i].nicename)] = i
	}
	children := make([][]int, len(in))
	blocked := make([]int, len(in))
	for i, t := range in {
		if t.parentNicename == "" {
			continue
		}
		parent, ok := index[termRefKey(t.kind, t.parentNicename)]
		if !ok || parent == i {
			continue
		}
		children[parent] = append(children[parent], i)
		blocked[i]++
	}
	queue := make([]int, 0, len(in))
	for i := range in {
		if blocked[i] == 0 {
			queue = append(queue, i)
		}
	}
	out := make([]importTerm, 0, len(in))
	emitted := make([]bool, len(in))
	for head := 0; head < len(queue); head++ {
		current := queue[head]
		if emitted[current] {
			continue
		}
		emitted[current] = true
		out = append(out, in[current])
		for _, child := range children[current] {
			blocked[child]--
			if blocked[child] == 0 {
				queue = append(queue, child)
			}
		}
	}
	// A cycle or missing parent is still deterministic; the term is created
	// without the missing parent link.
	for i := range in {
		if !emitted[i] {
			out = append(out, in[i])
		}
	}
	return out
}

func termRefKind(ref wxrTermRef) string {
	switch ref.Domain {
	case "category":
		return "category"
	case "post_tag", "tag":
		return "tag"
	default:
		return ""
	}
}

func termRefKey(kind, nicename string) string { return kind + "/" + nicename }

// wordpressTermSourceID is the identity scanWXR writes for one category or
// tag. WordPress calls tags post_tag there while Sill's taxonomy is tag.
func wordpressTermSourceID(kind, sourceID string) string {
	if kind == "tag" {
		kind = "post_tag"
	}
	return kind + ":" + sourceID
}

func importableWXRItem(item *wxrItem) bool {
	postType := item.fields["post_type"]
	if postType != "post" && postType != "page" {
		return false
	}
	switch item.fields["status"] {
	case "publish", "draft", "pending", "private", "future":
		return item.fields["post_id"] != ""
	default:
		return false
	}
}

func importableWXRMedia(item *wxrItem) bool {
	if item.fields["status"] == "auto-draft" || item.fields["status"] == "trash" {
		return false
	}
	return item.fields["post_type"] == "attachment" && item.fields["post_id"] != "" && item.fields["attachment_url"] != ""
}

func skippedImportObjects(doc wxrImportDocument) int {
	count := 0
	for i := range doc.items {
		if !importableWXRItem(&doc.items[i]) && !importableWXRMedia(&doc.items[i]) && !importableWXRMenuItem(&doc.items[i]) {
			count++
		}
	}
	return count
}

func (w *ExecuteWorker) processUnit(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string,
	unit importUnit, state *executeState, refs *importReferences) error {
	switch unit.phase {
	case "authors":
		return w.processAuthor(ctx, tx, runID, sourceRef, unit.author, state, refs)
	case "terms":
		return w.processTerm(ctx, tx, runID, sourceRef, unit.term, state, refs)
	case "menus":
		return w.processMenu(ctx, tx, runID, sourceRef, unit.menu, state, refs)
	default:
		return w.processEntry(ctx, tx, runID, sourceRef, unit.item, state, refs)
	}
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func importTarget(ctx context.Context, q rowQuerier, sourceRef, kind, sourceID string, forUpdate bool) (*uuid.UUID, string, error) {
	lock := ""
	if forUpdate {
		lock = " FOR UPDATE"
	}
	var targetID *uuid.UUID
	var targetType string
	err := q.QueryRow(ctx, `SELECT target_id, target_type FROM wordpress_import_map
		WHERE source_ref = $1 AND kind = $2 AND source_id = $3`+lock, sourceRef, kind, sourceID).Scan(&targetID, &targetType)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return targetID, targetType, nil
}

func importTargetTx(ctx context.Context, tx pgx.Tx, sourceRef, kind, sourceID string) (*uuid.UUID, string, error) {
	return importTarget(ctx, tx, sourceRef, kind, sourceID, true)
}

func markImportTargetTx(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string, obj ObjectIdentity, targetID *uuid.UUID, targetType string) error {
	_, err := tx.Exec(ctx, `INSERT INTO wordpress_import_map (source_ref, kind, source_id, target_id, target_type, hash, first_run_id, last_run_id, error)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7, '')
		ON CONFLICT (source_ref, kind, source_id) DO UPDATE
		SET target_id = EXCLUDED.target_id, target_type = EXCLUDED.target_type,
			last_run_id = EXCLUDED.last_run_id, hash = EXCLUDED.hash, error = '', updated_at = now()`,
		sourceRef, obj.Kind, obj.SourceID, targetID, targetType, obj.Hash, runID)
	return err
}

func markImportFailureTx(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string, obj ObjectIdentity, reason string) error {
	_, err := tx.Exec(ctx, `INSERT INTO wordpress_import_map (source_ref, kind, source_id, target_id, target_type, hash, first_run_id, last_run_id, error)
		VALUES ($1, $2, $3, NULL, 'failed', $4, $5, $5, $6)
		ON CONFLICT (source_ref, kind, source_id) DO UPDATE
		SET target_id = NULL, target_type = 'failed', last_run_id = EXCLUDED.last_run_id,
			hash = EXCLUDED.hash, error = EXCLUDED.error, updated_at = now()`,
		sourceRef, obj.Kind, obj.SourceID, obj.Hash, runID, reason)
	return err
}

type mediaUnitAction string

const (
	mediaUnitSkipSuccess mediaUnitAction = "skip-success"
	mediaUnitExisting    mediaUnitAction = "existing"
	mediaUnitCreated     mediaUnitAction = "created"
	mediaUnitFailed      mediaUnitAction = "failed"
)

type mediaUnitResult struct {
	action  mediaUnitAction
	target  importMediaTarget
	failure string
}

// wordpressMediaID gives one WordPress attachment the same media id on every
// attempt. A crash after the media write but before the map write can then
// resume by attaching that row instead of downloading or inserting it again.
func wordpressMediaID(sourceRef, postID string) uuid.UUID {
	return uuid.NewSHA1(uuid.MustParse("7c53e0fb-825f-4a4a-9703-89dbf40b248f"), []byte(sourceRef+"\x00"+postID))
}

func importTargetFromMedia(item media.Item) importMediaTarget {
	target := importMediaTarget{id: item.ID, src: item.URL, mime: item.MIME}
	if item.Width != nil && item.Height != nil {
		target.width, target.height = *item.Width, *item.Height
	}
	return target
}

func attachmentFilename(item *wxrItem) string {
	if u, err := url.Parse(item.fields["attachment_url"]); err == nil {
		if name := path.Base(u.Path); name != "" && name != "." && name != "/" {
			return name
		}
	}
	if title := strings.TrimSpace(item.fields["title"]); title != "" {
		return title
	}
	return "wordpress-attachment-" + item.fields["post_id"]
}

func (w *ExecuteWorker) prepareMediaUnit(ctx context.Context, sourceRef string, item *wxrItem, refs *importReferences) (*mediaUnitResult, error) {
	postID := item.fields["post_id"]
	targetID, _, err := importTarget(ctx, w.pool, sourceRef, "media", postID, false)
	if err != nil {
		return nil, err
	}
	if targetID != nil {
		target := refs.mediaTargets[postID]
		return &mediaUnitResult{action: mediaUnitSkipSuccess, target: target}, nil
	}
	mediaID := wordpressMediaID(sourceRef, postID)
	existing, err := w.media.Get(ctx, mediaID)
	if err == nil {
		return &mediaUnitResult{action: mediaUnitExisting, target: importTargetFromMedia(existing)}, nil
	}
	if !errors.Is(err, media.ErrNotFound) {
		return nil, err
	}
	data, failure, err := w.fetcher.fetch(ctx, item.fields["attachment_url"], w.mediaMaxBytes)
	if err != nil {
		return nil, err
	}
	if failure != "" {
		return &mediaUnitResult{action: mediaUnitFailed, failure: failure}, nil
	}
	created, err := w.media.CreateWithID(ctx, mediaID, attachmentFilename(item), item.meta["_wp_attachment_image_alt"], item.excerpt, nil, bytes.NewReader(data), w.mediaMaxBytes, refs.uploadedBy)
	if err != nil && db.IsUniqueViolation(err) {
		if existing, getErr := w.media.Get(ctx, mediaID); getErr == nil {
			return &mediaUnitResult{action: mediaUnitExisting, target: importTargetFromMedia(existing)}, nil
		}
	}
	if err != nil {
		var validation media.ValidationError
		if errors.As(err, &validation) {
			return &mediaUnitResult{action: mediaUnitFailed, failure: validation.Msg}, nil
		}
		return nil, err
	}
	return &mediaUnitResult{action: mediaUnitCreated, target: importTargetFromMedia(created)}, nil
}

func (w *ExecuteWorker) commitMediaUnit(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string,
	item *wxrItem, result *mediaUnitResult, state *executeState, refs *importReferences) error {
	if result == nil {
		return errors.New("media unit was not prepared")
	}
	postID := item.fields["post_id"]
	obj := ObjectIdentity{Kind: "media", SourceID: postID, Hash: item.fields["post_modified_gmt"]}
	switch result.action {
	case mediaUnitSkipSuccess:
		state.report.MediaSkipped++
		if result.target.id != uuid.Nil {
			refs.mediaTargets[postID] = result.target
		}
		return nil
	case mediaUnitFailed:
		return markImportFailureTx(ctx, tx, runID, sourceRef, obj, result.failure)
	case mediaUnitExisting, mediaUnitCreated:
		refs.mediaTargets[postID] = result.target
		state.report.MediaCreated++
		targetID := result.target.id
		return markImportTargetTx(ctx, tx, runID, sourceRef, obj, &targetID, "media")
	default:
		return errors.New("unknown media unit action")
	}
}

func loadMediaErrors(ctx context.Context, pool *pgxpool.Pool, sourceRef string, mediaIDs map[string]bool) ([]MediaItemError, error) {
	rows, err := pool.Query(ctx, `SELECT source_id, error FROM wordpress_import_map
		WHERE source_ref = $1 AND kind = 'media' AND target_type = 'failed' AND error <> ''
		ORDER BY source_id`, sourceRef)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MediaItemError{}
	for rows.Next() {
		var item MediaItemError
		if err := rows.Scan(&item.SourceID, &item.Reason); err != nil {
			return nil, err
		}
		if mediaIDs[item.SourceID] {
			out = append(out, item)
		}
	}
	return out, rows.Err()
}

func canonicalMediaURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

var wordpressSizeSuffix = regexp.MustCompile(`-\d+x\d+(\.[^./]+)$`)

func mediaURLKeys(raw string) []string {
	canonical := canonicalMediaURL(raw)
	if canonical == "" {
		return nil
	}
	keys := []string{canonical}
	u, err := url.Parse(canonical)
	if err != nil {
		return keys
	}
	unsized := wordpressSizeSuffix.ReplaceAllString(u.Path, "$1")
	if unsized != u.Path {
		unsizedURL := *u
		unsizedURL.Path = unsized
		keys = append(keys, unsizedURL.String())
	}
	return keys
}

func usableImportImage(target importMediaTarget, ref gutenberg.ImageRef) bool {
	return strings.HasPrefix(target.mime, "image/") &&
		((target.width > 0 && target.height > 0) || (ref.Width > 0 && ref.Height > 0))
}

func resolveImportImage(refs *importReferences, ref gutenberg.ImageRef) (gutenberg.Media, bool) {
	if ref.ID > 0 {
		if target, ok := refs.mediaTargets[strconv.Itoa(ref.ID)]; ok && usableImportImage(target, ref) {
			return gutenberg.Media{Src: target.src, Width: target.width, Height: target.height}, true
		}
	}
	for _, key := range mediaURLKeys(ref.URL) {
		sourceID, ok := refs.mediaSourceByURL[key]
		if !ok {
			continue
		}
		if target, ok := refs.mediaTargets[sourceID]; ok && usableImportImage(target, ref) {
			return gutenberg.Media{Src: target.src, Width: target.width, Height: target.height}, true
		}
	}
	return gutenberg.Media{}, false
}

func (w *ExecuteWorker) processAuthor(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string,
	a *importAuthor, state *executeState, refs *importReferences) error {
	obj := ObjectIdentity{Kind: "author", SourceID: a.sourceID}
	targetID, targetType, err := importTargetTx(ctx, tx, sourceRef, obj.Kind, obj.SourceID)
	if err != nil {
		return err
	}
	if targetID != nil {
		refs.authorTargets[a.sourceID] = *targetID
		return nil
	}
	if targetType == "skipped" {
		return nil
	}
	followup := func(reason string) {
		state.report.AccountFollowUp = append(state.report.AccountFollowUp, AccountFollowUp{
			SourceID: a.sourceID, Login: a.login, Email: a.email, Reason: reason,
		})
	}
	addr, mailErr := mail.ParseAddress(a.email)
	if a.email == "" || mailErr != nil || addr.Address != a.email || len(a.email) > 320 {
		followup("the export has no usable email address; create or complete the account by hand")
		return markImportTargetTx(ctx, tx, runID, sourceRef, obj, nil, "skipped")
	}
	imported, err := w.auth.ImportUsersDetailedTx(ctx, tx, []auth.ImportUser{{
		Email: a.email, Name: truncateBytes(a.name, 200), Role: auth.RoleContributor,
	}})
	if err != nil {
		return err
	}
	user := imported[0]
	refs.authorTargets[a.sourceID] = user.ID
	if user.Existing {
		state.report.UsersExisting++
	} else {
		state.report.UsersCreated++
	}
	if user.NeedsPasswordReset {
		followup("WXR authors never carry passwords; reset the password before sign-in")
	}
	return markImportTargetTx(ctx, tx, runID, sourceRef, obj, &user.ID, "user")
}

func (w *ExecuteWorker) processTerm(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string,
	t *importTerm, state *executeState, refs *importReferences) error {
	obj := ObjectIdentity{Kind: "term", SourceID: wordpressTermSourceID(t.kind, t.sourceID)}
	targetID, targetType, err := importTargetTx(ctx, tx, sourceRef, obj.Kind, obj.SourceID)
	if err != nil {
		return err
	}
	key := termRefKey(t.kind, t.nicename)
	if targetID != nil {
		refs.termTargets[key] = *targetID
		if targetType == "term" {
			state.report.TermsSkipped++
		}
		return nil
	}
	if targetType == "skipped" {
		return nil
	}
	var parentID *uuid.UUID
	if t.parentNicename != "" {
		if id, ok := refs.termTargets[termRefKey(t.kind, t.parentNicename)]; ok {
			parentID = &id
		}
	}
	term, err := w.terms.CreateTx(ctx, tx, termspkg.Input{
		Taxonomy:    t.kind,
		Lang:        refs.lang,
		Slug:        importSlug(t.nicename, "term-"+t.sourceID),
		Name:        truncateBytes(t.name, 200),
		Description: t.description,
		ParentID:    parentID,
	})
	if err != nil {
		return err
	}
	refs.termTargets[key] = term.ID
	state.report.TermsCreated++
	return markImportTargetTx(ctx, tx, runID, sourceRef, obj, &term.ID, "term")
}

func (w *ExecuteWorker) processEntry(ctx context.Context, tx pgx.Tx, runID uuid.UUID, sourceRef string,
	item *wxrItem, state *executeState, refs *importReferences) error {
	postID := item.fields["post_id"]
	kind := item.fields["post_type"]
	obj := ObjectIdentity{Kind: kind, SourceID: postID, Hash: item.fields["post_modified_gmt"]}
	targetID, _, err := importTargetTx(ctx, tx, sourceRef, obj.Kind, obj.SourceID)
	if err != nil {
		return err
	}
	if targetID != nil {
		refs.entryTargets[entryRefKey(kind, postID)] = *targetID
		state.report.EntriesSkipped++
		return nil
	}
	converted := gutenberg.Convert(item.content, gutenberg.Options{ResolveImage: func(ref gutenberg.ImageRef) (gutenberg.Media, bool) {
		return resolveImportImage(refs, ref)
	}})
	title := strings.TrimSpace(item.fields["title"])
	if title == "" {
		title = "Untitled " + postID
	}
	slug := importSlug(item.fields["post_name"], kind+"-"+postID)
	status := "draft"
	var publishedAt, publishAt *time.Time
	createdAt := parseWXRDate(item.fields["post_date_gmt"])
	if createdAt == nil {
		createdAt = parseWXRDate(item.fields["post_date"])
	}
	updatedAt := parseWXRDate(item.fields["post_modified_gmt"])
	if updatedAt == nil {
		updatedAt = parseWXRDate(item.fields["post_modified"])
	}
	sourceDate := parseWXRDate(item.fields["post_date_gmt"])
	if sourceDate == nil {
		sourceDate = parseWXRDate(item.fields["post_date"])
	}
	switch item.fields["status"] {
	case "publish":
		status = "published"
		publishedAt = sourceDate
	case "private":
		status = "private"
		publishedAt = sourceDate
	case "future":
		// A missed schedule cannot be stored in the past; the post stays a
		// draft rather than becoming public during the import.
		if sourceDate != nil && sourceDate.After(time.Now()) {
			status = "scheduled"
			publishAt = sourceDate
		}
	}
	if item.fields["post_password"] != "" {
		// Sill has no password-protected public entries; keep the body out
		// of public output.
		status = "draft"
		publishedAt = nil
		publishAt = nil
	}
	var authorID *uuid.UUID
	login := item.fields["creator"]
	if login == "" {
		login = item.fields["post_author"]
	}
	if sourceID, ok := refs.authorLogins[login]; ok {
		if id, ok := refs.authorTargets[sourceID]; ok {
			authorID = &id
		}
	} else if id, ok := refs.authorTargets[login]; ok {
		authorID = &id
	}
	var excerpt *string
	if text := truncateRunes(item.excerpt, content.MaxExcerpt); text != "" {
		excerpt = &text
	}
	coverMediaID := content.OptionalID{}
	if thumbnailID := item.meta["_thumbnail_id"]; thumbnailID != "" {
		if target, ok := refs.mediaTargets[thumbnailID]; ok && strings.HasPrefix(target.mime, "image/") {
			id := target.id
			coverMediaID = content.OptionalID{Set: true, ID: &id}
		}
	}
	entries, _, err := w.content.ImportEntriesTx(ctx, tx, []content.ImportEntry{{
		Input: content.Input{
			Type:         kind,
			Slug:         slug,
			Lang:         refs.lang,
			Title:        truncateBytes(title, 500),
			Body:         converted.Body,
			SEO:          json.RawMessage(`{}`),
			PublishAt:    publishAt,
			Excerpt:      excerpt,
			AuthorID:     authorID,
			CoverMediaID: coverMediaID,
		},
		Status:      status,
		PublishedAt: publishedAt,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}})
	if err != nil {
		return err
	}
	entry := entries[0]
	termIDs := []uuid.UUID{}
	seenTerm := map[uuid.UUID]bool{}
	for _, ref := range item.terms {
		termKind := termRefKind(ref)
		if termKind == "" {
			continue
		}
		nicename := ref.Nicename
		if nicename == "" {
			nicename = importSlug(ref.Name, "term")
		}
		if id, ok := refs.termTargets[termRefKey(termKind, nicename)]; ok && !seenTerm[id] {
			termIDs = append(termIDs, id)
			seenTerm[id] = true
		}
	}
	if len(termIDs) != 0 {
		if err := w.terms.SetEntryTermsTx(ctx, tx, entry.ID, termIDs); err != nil {
			return err
		}
	}
	refs.entryTargets[entryRefKey(kind, postID)] = entry.ID
	state.report.EntriesCreated++
	return markImportTargetTx(ctx, tx, runID, sourceRef, obj, &entry.ID, "entry")
}

var importSlugSep = regexp.MustCompile(`[^a-z0-9]+`)

func importSlug(raw, fallback string) string {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if !sillSlug.MatchString(slug) {
		slug = importSlugSep.ReplaceAllString(slug, "-")
		slug = strings.Trim(slug, "-")
	}
	if slug == "" {
		slug = strings.ToLower(strings.TrimSpace(fallback))
		slug = importSlugSep.ReplaceAllString(slug, "-")
		slug = strings.Trim(slug, "-")
	}
	if len(slug) > 200 {
		slug = strings.Trim(slug[:200], "-")
	}
	if slug == "" {
		slug = "imported"
	}
	return slug
}

func parseWXRDate(value string) *time.Time {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "0000-00-00") {
		return nil
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05", value, time.UTC)
	if err != nil {
		return nil
	}
	return &t
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max])
}

func truncateBytes(s string, max int) string {
	s = strings.TrimSpace(s)
	for len(s) > max {
		_, size := utf8.DecodeLastRuneInString(s)
		if size == 0 {
			break
		}
		s = s[:len(s)-size]
	}
	return s
}

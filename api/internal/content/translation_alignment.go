package content

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Kinds of BlockChange.
const (
	BlockChanged = "changed"
	BlockAdded   = "added"
	BlockRemoved = "removed"
)

// BlockChange is one place where the source body differs from the source as
// the translation last recorded it. Index is the block's position in the
// current source body and RecordedIndex its position in the recorded one; a
// changed block has both, an added block only Index, a removed block only
// RecordedIndex.
type BlockChange struct {
	Change        string `json:"change"`
	Index         *int   `json:"index,omitempty"`
	RecordedIndex *int   `json:"recorded_index,omitempty"`
}

// TranslationAlignment matches a translation's body against its source's for
// side-by-side translation. Blocks have no identity shared across languages,
// so they are aligned by position. The source is read as the translator sees
// it: its working draft, when it has one, stands for its title, body, SEO,
// excerpt and cover.
type TranslationAlignment struct {
	SourceEntryID uuid.UUID `json:"source_entry_id"`
	// SourceAuthorID lets the caller check access to the source entry.
	SourceAuthorID *uuid.UUID `json:"-"`
	SourceVersion  int        `json:"source_version"`
	// ParagraphsTotal counts the source's text blocks and sections. One counts
	// as translated when the translation's block at the same position has the
	// same type and its text is not empty and not a copy of the source's.
	ParagraphsTotal      int `json:"paragraphs_total"`
	ParagraphsTranslated int `json:"paragraphs_translated"`
	// RecordedSourceVersion is the source version the translation was last
	// brought up to date with. It is nil when none was recorded, and the
	// *Changed fields and ChangedBlocks then say nothing: ChangedBlocks is nil.
	RecordedSourceVersion *int `json:"recorded_source_version"`
	TitleChanged          bool `json:"title_changed"`
	SEOChanged            bool `json:"seo_changed"`
	ExcerptChanged        bool `json:"excerpt_changed"`
	CoverChanged          bool `json:"cover_changed"`
	// FieldsChanged covers the custom fields each language has its own value
	// for. A shared field reaches the translation by itself.
	FieldsChanged bool          `json:"fields_changed"`
	ChangedBlocks []BlockChange `json:"changed_blocks"`
}

// recordSourceRevisionTx stores the group's source, as it is now with its
// working draft, on each translation in ids. It skips an id that is itself the
// source or whose group has none.
func recordSourceRevisionTx(ctx context.Context, tx pgx.Tx, ids ...uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE entries t SET source_version = s.version,
			source_title = COALESCE(d.title, s.title), source_body = COALESCE(d.body, s.body),
			source_seo = COALESCE(d.seo, s.seo), source_excerpt = COALESCE(d.excerpt, s.excerpt),
			source_cover_media_id = CASE WHEN d.entry_id IS NULL THEN s.cover_media_id ELSE d.cover_media_id END,
			source_fields = COALESCE(d.fields, s.fields), source_type = COALESCE(d.type, s.type)
		FROM entries s JOIN languages l ON l.code = s.lang AND l.is_default
		LEFT JOIN entry_drafts d ON d.entry_id = s.id
		WHERE t.id = ANY($1) AND s.translation_group = t.translation_group AND s.id <> t.id`, ids)
	return err
}

// TranslationAlignment returns the translation id's paragraph progress and the
// places its source changed since the translation recorded it. The working
// drafts of both entries count as their content. It returns ErrNotFound when
// the entry does not exist and a ValidationError when its group has no other
// entry in the default language to translate from.
func (s *Store) TranslationAlignment(ctx context.Context, id uuid.UUID) (TranslationAlignment, error) {
	var a TranslationAlignment
	var body, recordedBody, sourceBody, recordedFields, sourceFields []byte
	var recordedType string
	var sourceType *string
	var sourceID *uuid.UUID
	var sourceVersion *int
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(d.body, t.body), t.source_version, t.source_body,
			s.id, s.author_id, s.version, s.body,
			t.source_title IS DISTINCT FROM s.title, t.source_seo IS DISTINCT FROM s.seo,
			t.source_excerpt IS DISTINCT FROM s.excerpt, t.source_cover_media_id IS DISTINCT FROM s.cover_media_id,
			t.source_type, t.source_fields, s.type, s.fields
		FROM entries t
		LEFT JOIN entry_drafts d ON d.entry_id = t.id
		LEFT JOIN LATERAL (SELECT s.id, s.author_id, s.version, COALESCE(sd.title, s.title) AS title,
				COALESCE(sd.body, s.body) AS body, COALESCE(sd.seo, s.seo) AS seo, COALESCE(sd.excerpt, s.excerpt) AS excerpt,
				CASE WHEN sd.entry_id IS NULL THEN s.cover_media_id ELSE sd.cover_media_id END AS cover_media_id,
				COALESCE(sd.fields, s.fields) AS fields, COALESCE(sd.type, s.type) AS type
			FROM entries s
			JOIN languages l ON l.code = s.lang AND l.is_default
			LEFT JOIN entry_drafts sd ON sd.entry_id = s.id
			WHERE s.translation_group = t.translation_group AND s.id <> t.id) s ON true
		WHERE t.id = $1`, id).Scan(&body, &a.RecordedSourceVersion, &recordedBody,
		&sourceID, &a.SourceAuthorID, &sourceVersion, &sourceBody,
		&a.TitleChanged, &a.SEOChanged, &a.ExcerptChanged, &a.CoverChanged,
		&recordedType, &recordedFields, &sourceType, &sourceFields)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	if sourceID == nil {
		return TranslationAlignment{}, ValidationError{Msg: "the entry has no source: its translation group has no other entry in the default language", Field: "lang"}
	}
	a.SourceEntryID, a.SourceVersion = *sourceID, *sourceVersion
	var blocks, source []any
	if err := json.Unmarshal(body, &blocks); err != nil {
		return a, err
	}
	if err := json.Unmarshal(sourceBody, &source); err != nil {
		return a, err
	}
	a.ParagraphsTotal, a.ParagraphsTranslated = paragraphProgress(source, blocks)
	if a.RecordedSourceVersion == nil {
		a.TitleChanged, a.SEOChanged, a.ExcerptChanged, a.CoverChanged = false, false, false, false
		return a, nil
	}
	a.FieldsChanged = s.translatableFieldsChanged(Entry{Type: recordedType, fields: recordedFields}, Entry{Type: *sourceType, fields: sourceFields})
	// Both bodies come out of jsonb, which writes them in one canonical form,
	// so equal blocks have equal text.
	var recorded, current []json.RawMessage
	if err := json.Unmarshal(recordedBody, &recorded); err != nil {
		return a, err
	}
	if err := json.Unmarshal(sourceBody, &current); err != nil {
		return a, err
	}
	a.ChangedBlocks = diffBlocks(rawKeys(recorded), rawKeys(current))
	return a, nil
}

func rawKeys(blocks []json.RawMessage) []string {
	keys := make([]string, len(blocks))
	for i, b := range blocks {
		keys[i] = string(b)
	}
	return keys
}

func paragraphProgress(source, translation []any) (total, translated int) {
	for i, b := range source {
		t := blockType(b)
		if t != "block" && !IsSection(t) {
			continue
		}
		total++
		if i >= len(translation) || blockType(translation[i]) != t {
			continue
		}
		if text := blockText(translation[i]); strings.TrimSpace(text) != "" && text != blockText(b) {
			translated++
		}
	}
	return total, translated
}

func blockType(b any) string {
	m, _ := b.(map[string]any)
	t, _ := m["_type"].(string)
	return t
}

func blockText(b any) string {
	m, _ := b.(map[string]any)
	if t, _ := m["_type"].(string); IsSection(t) {
		return sectionText(m)
	}
	children, _ := m["children"].([]any)
	var sb strings.Builder
	for _, c := range children {
		span, _ := c.(map[string]any)
		text, _ := span["text"].(string)
		sb.WriteString(text)
	}
	return sb.String()
}

// maxDiffCells bounds the table diffBlocks fills, so a body of many thousands
// of blocks costs at most a few megabytes.
const maxDiffCells = 1 << 20

// diffBlocks keeps the longest common run of identical blocks and reports the
// rest. Within each stretch between kept blocks, removed and added blocks are
// paired in order as changed blocks. Blocks are compared by key. Equal blocks
// at the start and end are kept without a table; when the middle is still too
// large for one, its blocks are compared by position instead.
func diffBlocks(recorded, current []string) []BlockChange {
	start := 0
	for start < len(recorded) && start < len(current) && recorded[start] == current[start] {
		start++
	}
	endR, endC := len(recorded), len(current)
	for endR > start && endC > start && recorded[endR-1] == current[endC-1] {
		endR--
		endC--
	}
	r, c := recorded[start:endR], current[start:endC]
	n, m := len(r), len(c)
	changes := []BlockChange{}
	var removed, added []int
	flush := func() {
		k := 0
		for ; k < len(removed) && k < len(added); k++ {
			changes = append(changes, BlockChange{Change: BlockChanged, Index: &added[k], RecordedIndex: &removed[k]})
		}
		for _, ri := range removed[k:] {
			changes = append(changes, BlockChange{Change: BlockRemoved, RecordedIndex: &ri})
		}
		for _, ai := range added[k:] {
			changes = append(changes, BlockChange{Change: BlockAdded, Index: &ai})
		}
		removed, added = nil, nil
	}
	if n*m > maxDiffCells {
		for k := 0; k < max(n, m); k++ {
			if k < n && k < m && r[k] == c[k] {
				flush()
				continue
			}
			if k < n {
				removed = append(removed, start+k)
			}
			if k < m {
				added = append(added, start+k)
			}
		}
		flush()
		return changes
	}
	// lcs[i*(m+1)+j] is the length of the longest common run of r[i:] and c[j:].
	w := m + 1
	lcs := make([]int32, (n+1)*w)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if r[i] == c[j] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			} else {
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	for i, j := 0, 0; i < n || j < m; {
		switch {
		case i < n && j < m && r[i] == c[j]:
			flush()
			i++
			j++
		case j == m || (i < n && lcs[(i+1)*w+j] >= lcs[i*w+j+1]):
			removed = append(removed, start+i)
			i++
		default:
			added = append(added, start+j)
			j++
		}
	}
	flush()
	return changes
}

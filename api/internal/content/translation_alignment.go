package content

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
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
// so they are aligned by position.
type TranslationAlignment struct {
	SourceEntryID uuid.UUID `json:"source_entry_id"`
	SourceVersion int       `json:"source_version"`
	// ParagraphsTotal counts the source's text blocks. A text block counts as
	// translated when the translation's block at the same position is a text
	// block whose text is not empty and not a copy of the source's.
	ParagraphsTotal      int `json:"paragraphs_total"`
	ParagraphsTranslated int `json:"paragraphs_translated"`
	// RecordedSourceVersion is the source version the translation was last
	// brought up to date with. It is nil when none was recorded, and
	// TitleChanged and ChangedBlocks then say nothing: ChangedBlocks is nil.
	RecordedSourceVersion *int          `json:"recorded_source_version"`
	TitleChanged          bool          `json:"title_changed"`
	ChangedBlocks         []BlockChange `json:"changed_blocks"`
}

// recordSourceRevisionTx stores the group's source, as it is now, on the
// translation id. It does nothing when id is itself the source.
func recordSourceRevisionTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE entries t SET source_version = s.version, source_title = s.title, source_body = s.body
		FROM entries s JOIN languages l ON l.code = s.lang AND l.is_default
		WHERE t.id = $1 AND s.translation_group = t.translation_group AND s.id <> t.id`, id)
	return err
}

// TranslationAlignment returns the translation id's paragraph progress and the
// places its source changed since the translation recorded it. The
// translation's working draft counts as its body. It returns ErrNotFound when
// the entry does not exist and a ValidationError when its group has no other
// entry in the default language to translate from.
func (s *Store) TranslationAlignment(ctx context.Context, id uuid.UUID) (TranslationAlignment, error) {
	var a TranslationAlignment
	var body, recordedBody, sourceBody []byte
	var recordedTitle, sourceTitle *string
	var sourceID *uuid.UUID
	var sourceVersion *int
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(d.body, t.body), t.source_version, t.source_title, t.source_body,
			s.id, s.version, s.title, s.body
		FROM entries t
		LEFT JOIN entry_drafts d ON d.entry_id = t.id
		LEFT JOIN LATERAL (SELECT s.id, s.version, s.title, s.body FROM entries s
			JOIN languages l ON l.code = s.lang AND l.is_default
			WHERE s.translation_group = t.translation_group AND s.id <> t.id) s ON true
		WHERE t.id = $1`, id).Scan(&body, &a.RecordedSourceVersion, &recordedTitle, &recordedBody,
		&sourceID, &sourceVersion, &sourceTitle, &sourceBody)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	if sourceID == nil {
		return a, ValidationError{Msg: "the entry has no source: its translation group has no other entry in the default language", Field: "lang"}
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
		return a, nil
	}
	var recorded []any
	if err := json.Unmarshal(recordedBody, &recorded); err != nil {
		return a, err
	}
	a.TitleChanged = recordedTitle == nil || *recordedTitle != *sourceTitle
	a.ChangedBlocks = diffBlocks(recorded, source)
	return a, nil
}

func paragraphProgress(source, translation []any) (total, translated int) {
	for i, b := range source {
		if blockType(b) != "block" {
			continue
		}
		total++
		if i >= len(translation) || blockType(translation[i]) != "block" {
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
	children, _ := m["children"].([]any)
	var sb strings.Builder
	for _, c := range children {
		span, _ := c.(map[string]any)
		text, _ := span["text"].(string)
		sb.WriteString(text)
	}
	return sb.String()
}

// diffBlocks keeps the longest common run of identical blocks and reports the
// rest. Within each stretch between kept blocks, removed and added blocks are
// paired in order as changed blocks.
func diffBlocks(recorded, current []any) []BlockChange {
	n, m := len(recorded), len(current)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if reflect.DeepEqual(recorded[i], current[j]) {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	changes := []BlockChange{}
	var removed, added []int
	flush := func() {
		k := 0
		for ; k < len(removed) && k < len(added); k++ {
			changes = append(changes, BlockChange{Change: BlockChanged, Index: &added[k], RecordedIndex: &removed[k]})
		}
		for _, r := range removed[k:] {
			changes = append(changes, BlockChange{Change: BlockRemoved, RecordedIndex: &r})
		}
		for _, a := range added[k:] {
			changes = append(changes, BlockChange{Change: BlockAdded, Index: &a})
		}
		removed, added = nil, nil
	}
	for i, j := 0, 0; i < n || j < m; {
		switch {
		case i < n && j < m && reflect.DeepEqual(recorded[i], current[j]):
			flush()
			i++
			j++
		case j == m || (i < n && lcs[i+1][j] >= lcs[i][j+1]):
			removed = append(removed, i)
			i++
		default:
			added = append(added, j)
			j++
		}
	}
	flush()
	return changes
}

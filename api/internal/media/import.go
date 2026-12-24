package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

// UploadMetadata is what the upload checks derive from a file's bytes. MIME,
// dimensions, size, hash and placeholder never come from the name or type a
// caller declares.
type UploadMetadata struct {
	MIME          string
	Size          int64
	Width         *int
	Height        *int
	SHA256        string
	Blurhash      string
	DominantColor string
}

// PreparedUpload is a file that has passed the upload checks, with the bytes
// to store. Data can differ from the input: image metadata that does not draw
// the picture is stripped.
type PreparedUpload struct {
	UploadMetadata
	Data []byte
}

// PrepareUpload reads at most max bytes, checks the file type and image
// rules every upload uses, and returns the sanitized bytes and their metadata.
func PrepareUpload(r io.Reader, max int64) (PreparedUpload, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return PreparedUpload{}, err
	}
	if int64(len(data)) > max {
		return PreparedUpload{}, ValidationError{Msg: "file is too large", Field: "file"}
	}
	mime := storage.Sniff(data)
	if _, ok := allowed[mime]; !ok {
		return PreparedUpload{}, ValidationError{Msg: "unsupported file type", Field: "file"}
	}
	data, widthValue, heightValue, err := sanitizeUpload(data, mime)
	if err != nil {
		return PreparedUpload{}, err
	}
	var width, height *int
	if widthValue > 0 {
		width, height = &widthValue, &heightValue
	}
	sum := sha256.Sum256(data)
	hash, dominant := placeholder(data, mime)
	return PreparedUpload{
		UploadMetadata: UploadMetadata{
			MIME: mime, Size: int64(len(data)), Width: width, Height: height,
			SHA256: hex.EncodeToString(sum[:]), Blurhash: hash, DominantColor: dominant,
		},
		Data: data,
	}, nil
}

// ImportText is the alt text and caption of one non-default language in an
// export bundle.
type ImportText struct {
	Lang    string `json:"lang"`
	Alt     string `json:"alt"`
	Caption string `json:"caption"`
}

// maxImportTexts is above the number of languages a site can sensibly have.
const maxImportTexts = 200

// ImportTexts reads at most maxImportTexts texts. An empty one takes 3 bytes in
// the file and 16 times that in memory, so more are refused before they are read.
type ImportTexts []ImportText

func (texts *ImportTexts) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	start, err := decoder.Token()
	if err != nil || start == nil {
		return err
	}
	if start != json.Delim('[') {
		return errors.New("translations must be a list")
	}
	var out ImportTexts
	for decoder.More() {
		if len(out) == maxImportTexts {
			return fmt.Errorf("a file can have at most %d translations", maxImportTexts)
		}
		var text ImportText
		if err := decoder.Decode(&text); err != nil {
			return err
		}
		out = append(out, text)
	}
	*texts = out
	return nil
}

// BundleMedia is one media.jsonl row in an export bundle. UploadedBy and
// FolderID describe the source library only; an import does not carry them.
type BundleMedia struct {
	ID         uuid.UUID   `json:"id"`
	StorageKey string      `json:"storage_key"`
	Filename   string      `json:"filename"`
	MIME       string      `json:"mime"`
	Size       int64       `json:"size"`
	Width      *int        `json:"width"`
	Height     *int        `json:"height"`
	Alt        string      `json:"alt"`
	Caption    string      `json:"caption"`
	SHA256     string      `json:"sha256"`
	UploadedBy *uuid.UUID  `json:"uploaded_by"`
	CreatedAt  time.Time   `json:"created_at"`
	FolderID   *uuid.UUID  `json:"folder_id"`
	FocalX     *float64    `json:"focal_x"`
	FocalY     *float64    `json:"focal_y"`
	URL        string      `json:"url"`
	Texts      ImportTexts `json:"translations,omitempty"`
}

// ImportItem is one validated bundle file ready to insert. Upload is derived
// from the file's bytes, not from the bundle's metadata.
type ImportItem struct {
	ID         uuid.UUID
	StorageKey string
	Filename   string
	Alt        string
	Caption    string
	CreatedAt  time.Time
	FocalX     *float64
	FocalY     *float64
	Upload     UploadMetadata
	Texts      []ImportText
}

// ValidateImportItem checks the storage key and the editorial metadata of one
// imported file. The file bytes have their own checks.
func ValidateImportItem(item ImportItem) error {
	if item.ID == uuid.Nil {
		return ValidationError{Msg: "id is required", Field: "id"}
	}
	if !madeKey(item.StorageKey, item.ID, item.Upload.MIME) {
		return ValidationError{Msg: "storage key does not name this file: want YYYY/MM/, optionally one more UUID directory, then the media id and the extension of the file's type", Field: "storage_key"}
	}
	if strings.TrimSpace(item.Filename) == "" {
		return ValidationError{Msg: "filename is required", Field: "filename"}
	}
	if item.CreatedAt.IsZero() {
		return ValidationError{Msg: "created_at is required", Field: "created_at"}
	}
	if err := validateText(item.Alt, item.Caption); err != nil {
		return err
	}
	if (item.FocalX == nil) != (item.FocalY == nil) {
		return ValidationError{Msg: "focal point needs both x and y", Field: "focal_point"}
	}
	if item.FocalX != nil {
		in := func(v float64) bool { return !math.IsNaN(v) && v >= 0 && v <= 1 }
		if !in(*item.FocalX) || !in(*item.FocalY) {
			return ValidationError{Msg: "focal point x and y must be between 0 and 1", Field: "focal_point"}
		}
	}
	seen := map[string]bool{}
	for _, text := range item.Texts {
		if strings.TrimSpace(text.Lang) == "" {
			return ValidationError{Msg: "translation lang is required", Field: "translations"}
		}
		if seen[text.Lang] {
			return ValidationError{Msg: "translation lang is repeated", Field: "translations"}
		}
		seen[text.Lang] = true
		if err := validateText(text.Alt, text.Caption); err != nil {
			return err
		}
	}
	return nil
}

var errKeyBeingDeleted = db.Conflict("a deleted file with the same storage key is still being removed; run the import again when the site has removed it")

// ExistingImportFile is a media row an import can collide with.
type ExistingImportFile struct {
	Item   Item
	Status string
}

// ImportCandidatesTx returns the rows whose ids or storage keys an import names,
// indexed both ways. Pending rows are included because their keys and ids are
// not free. It is a conflict when PurgeWorker still has to delete one of the
// keys: it would remove a file imported there.
func (s *Store) ImportCandidatesTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, keys []string) (map[uuid.UUID]ExistingImportFile, map[string]ExistingImportFile, error) {
	byID := map[uuid.UUID]ExistingImportFile{}
	byKey := map[string]ExistingImportFile{}
	if len(ids) == 0 && len(keys) == 0 {
		return byID, byKey, nil
	}
	rows, err := tx.Query(ctx, `SELECT id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,focal_x,focal_y,status
		FROM media WHERE id = ANY($1) OR storage_key = ANY($2)`, ids, keys)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var found ExistingImportFile
		if err := rows.Scan(&found.Item.ID, &found.Item.StorageKey, &found.Item.Filename, &found.Item.MIME, &found.Item.Size,
			&found.Item.Width, &found.Item.Height, &found.Item.Alt, &found.Item.Caption, &found.Item.SHA256,
			&found.Item.UploadedBy, &found.Item.CreatedAt, &found.Item.FolderID, &found.Item.FocalX, &found.Item.FocalY, &found.Status); err != nil {
			return nil, nil, err
		}
		found.Item.URL = "/media/" + found.Item.StorageKey
		byID[found.Item.ID] = found
		byKey[found.Item.StorageKey] = found
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// Read after the rows: a delete that took one away has queued its job.
	var deleting bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM river_job WHERE kind = $1 AND args->>'key' = ANY($2)
		AND state NOT IN ('completed', 'cancelled'))`, PurgeDeletedArgs{}.Kind(), keys).Scan(&deleting); err != nil {
		return nil, nil, err
	}
	if deleting {
		return nil, nil, errKeyBeingDeleted
	}
	return byID, byKey, nil
}

// ImportDeletes returns the ids of the jobs, finished ones included, with which
// PurgeWorker deletes a file at one of the keys. The cleanup job of a failed replace
// can queue one at any time (settleReplace), and it deletes a file that is stored
// while its row is not committed. An import therefore asks before ImportCandidatesTx
// and again as the last step of its transaction, and fails when there is a new one.
func (s *Store) ImportDeletes(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, keys []string) ([]int64, error) {
	rows, err := q.Query(ctx, `SELECT id FROM river_job WHERE kind = $1 AND args->>'key' = ANY($2)`, PurgeDeletedArgs{}.Kind(), keys)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// ImportRowsTx inserts validated files and their translations inside the
// caller's transaction. It writes no storage objects; the caller stores their
// bytes first and removes them again when the transaction fails.
func (s *Store) ImportRowsTx(ctx context.Context, tx pgx.Tx, items []ImportItem) error {
	if len(items) == 0 {
		return nil
	}
	tags := make([]string, 0, len(items))
	for _, item := range items {
		if err := ValidateImportItem(item); err != nil {
			return err
		}
		filename := cleanFilename(item.Filename, allowed[item.Upload.MIME])
		if _, err := tx.Exec(ctx, `INSERT INTO media
			(id,storage_key,filename,mime,size,width,height,alt,caption,sha256,uploaded_by,created_at,folder_id,blurhash,dominant_color,focal_x,focal_y,status)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULL,$11,NULL,NULLIF($12,''),NULLIF($13,''),$14,$15,'live')`,
			item.ID, item.StorageKey, filename, item.Upload.MIME, item.Upload.Size, item.Upload.Width, item.Upload.Height,
			item.Alt, item.Caption, item.Upload.SHA256, item.CreatedAt, item.Upload.Blurhash, item.Upload.DominantColor,
			item.FocalX, item.FocalY); err != nil {
			return err
		}
		for _, text := range item.Texts {
			if _, err := tx.Exec(ctx, `INSERT INTO media_translations (media_id,lang,alt,caption,updated_at)
				VALUES ($1,$2,$3,$4,now())`, item.ID, text.Lang, text.Alt, text.Caption); err != nil {
				return err
			}
		}
		tags = append(tags, "media:"+item.ID.String())
	}
	return s.notify.PublicContentChangedTx(ctx, tx, tags, mediaChange(ctx, nil, "Imported media files"))
}

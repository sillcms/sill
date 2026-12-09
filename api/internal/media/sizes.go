package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"

	"gocms/api/internal/storage"
)

// Size is a resized copy of an image, for srcset.
type Size struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	MIME   string `json:"mime"`
	Size   int64  `json:"size"`
	URL    string `json:"url"`
}

// sizeWidths are the widths generated for an image, each only when the image
// is wider.
var sizeWidths = []int{1920, 1280, 960, 640, 320}

// SizesQueue is the River queue that GenerateSizesArgs jobs run on.
const SizesQueue = "media"

// JobInserter queues River jobs in the caller's transaction; *river.Client[pgx.Tx] is one.
type JobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// SetSizeJobs sets the queue that uploads ask for resized copies on. Without
// it uploads keep only the original.
func (s *Store) SetSizeJobs(jobs JobInserter) {
	s.sizeJobs = jobs
}

// enqueueSizes is called inside the transaction that makes an upload live.
func (s *Store) enqueueSizes(ctx context.Context, tx pgx.Tx, id uuid.UUID, key, mime string) error {
	if s.sizeJobs == nil || !resizable(mime) {
		return nil
	}
	_, err := s.sizeJobs.InsertTx(ctx, tx, GenerateSizesArgs{MediaID: id, StorageKey: key}, nil)
	return err
}

// sizeKey names the copy of the object at key that is width pixels wide.
func sizeKey(key string, width int, mime string) string {
	return fmt.Sprintf("%s-%dw%s", strings.TrimSuffix(key, path.Ext(key)), width, allowed[mime])
}

// possibleSizeKeys lists every key a copy of the object at key can have, so
// copies can be removed even when no media_sizes row recorded them.
func possibleSizeKeys(key string) []string {
	keys := make([]string, 0, 2*len(sizeWidths))
	for _, width := range sizeWidths {
		keys = append(keys, sizeKey(key, width, "image/jpeg"), sizeKey(key, width, "image/png"))
	}
	return keys
}

// deleteObjects removes keys, treating an object already gone as removed.
func deleteObjects(ctx context.Context, driver storage.Driver, keys []string) error {
	var errs []error
	for _, key := range keys {
		if err := driver.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// resizable reports whether the standard library and x/image can decode the
// type. GIF is left out because a resized copy would lose its animation.
func resizable(mime string) bool {
	switch mime {
	case "image/jpeg", "image/png", "image/webp":
		return true
	}
	return false
}

type GenerateSizesArgs struct {
	MediaID uuid.UUID `json:"media_id"`
	// StorageKey lets a job whose media is already deleted find the copies
	// an earlier attempt wrote.
	StorageKey string `json:"storage_key"`
}

func (GenerateSizesArgs) Kind() string { return "media_sizes" }

func (GenerateSizesArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: SizesQueue, MaxAttempts: 5}
}

type SizesWorker struct {
	river.WorkerDefaults[GenerateSizesArgs]
	pool   *pgxpool.Pool
	driver storage.Driver
}

func NewSizesWorker(pool *pgxpool.Pool, driver storage.Driver) *SizesWorker {
	return &SizesWorker{pool: pool, driver: driver}
}

func (w *SizesWorker) Timeout(*river.Job[GenerateSizesArgs]) time.Duration { return 5 * time.Minute }

func (w *SizesWorker) Work(ctx context.Context, job *river.Job[GenerateSizesArgs]) error {
	id := job.Args.MediaID
	var key, mime string
	err := w.pool.QueryRow(ctx, `SELECT storage_key,mime FROM media WHERE id=$1 AND status='live'`, id).Scan(&key, &mime)
	if errors.Is(err, pgx.ErrNoRows) {
		return w.removeCopies(ctx, job.Args.StorageKey)
	}
	if err != nil {
		return err
	}
	if !resizable(mime) {
		return nil
	}
	r, err := w.driver.Open(ctx, key)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := io.ReadAll(r)
	closeErr := r.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	variants, err := resizeImage(data, mime)
	if err != nil {
		return fmt.Errorf("resize media %s: %w", id, err)
	}

	sizes := make([]storedSize, 0, len(variants))
	for _, v := range variants {
		k := sizeKey(key, v.width, v.mime)
		if err := w.driver.Put(ctx, k, bytes.NewReader(v.data), int64(len(v.data)), v.mime); err != nil {
			return err
		}
		sizes = append(sizes, storedSize{width: v.width, height: v.height, mime: v.mime, size: int64(len(v.data)), key: k})
	}

	live := true
	err = pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		// The row lock orders this against Store.Delete, which reads the sizes
		// to remove after taking the same lock.
		err := tx.QueryRow(ctx, `SELECT true FROM media WHERE id=$1 AND status='live' FOR UPDATE`, id).Scan(&live)
		if errors.Is(err, pgx.ErrNoRows) {
			live = false
			return nil
		}
		if err != nil {
			return err
		}
		for _, sz := range sizes {
			if _, err := tx.Exec(ctx, `INSERT INTO media_sizes (media_id,width,height,mime,size,storage_key) VALUES ($1,$2,$3,$4,$5,$6)
				ON CONFLICT (media_id,width) DO UPDATE SET height=excluded.height,mime=excluded.mime,size=excluded.size,storage_key=excluded.storage_key`,
				id, sz.width, sz.height, sz.mime, sz.size, sz.key); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !live {
		// The media was deleted while the copies were being written.
		return w.removeCopies(ctx, key)
	}
	return nil
}

// removeCopies deletes every copy of a deleted media object. A failure is
// returned so River retries the job.
func (w *SizesWorker) removeCopies(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	return deleteObjects(ctx, w.driver, possibleSizeKeys(key))
}

type storedSize struct {
	width, height int
	mime          string
	size          int64
	key           string
}

type variant struct {
	width, height int
	mime          string
	data          []byte
}

// resizeImage returns the copies of an image narrower than it, widest first.
// Widths are as displayed, after the JPEG orientation is applied, because the
// copies are written without EXIF.
func resizeImage(data []byte, mime string) ([]variant, error) {
	var cfg image.Config
	var err error
	if mime == "image/webp" {
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	} else {
		cfg, _, err = image.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || tooLarge(cfg.Width, cfg.Height) {
		return nil, errInvalidImage
	}
	var src image.Image
	if mime == "image/webp" {
		src, err = webp.Decode(bytes.NewReader(data))
	} else {
		src, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, err
	}

	orientation := 1
	if mime == "image/jpeg" {
		orientation = jpegFileOrientation(data)
	}
	turned := orientation >= 5 && orientation <= 8
	shownWidth, shownHeight := cfg.Width, cfg.Height
	if turned {
		shownWidth, shownHeight = shownHeight, shownWidth
	}
	outMIME := mime
	if mime == "image/webp" {
		outMIME = "image/png"
		if o, ok := src.(interface{ Opaque() bool }); ok && o.Opaque() {
			outMIME = "image/jpeg"
		}
	}

	var out []variant
	for _, width := range sizeWidths {
		if width >= shownWidth {
			continue
		}
		height := max(1, (shownHeight*width+shownWidth/2)/shownWidth)
		rawWidth, rawHeight := width, height
		if turned {
			rawWidth, rawHeight = height, width
		}
		dst := image.NewRGBA(image.Rect(0, 0, rawWidth, rawHeight))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		// Each copy is scaled from the previous, wider one, which is far
		// cheaper than scaling the full image every time.
		src = dst
		encoded, err := encodeImage(orient(dst, orientation), outMIME)
		if err != nil {
			return nil, err
		}
		out = append(out, variant{width: width, height: height, mime: outMIME, data: encoded})
	}
	return out, nil
}

func encodeImage(img image.Image, mime string) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	if mime == "image/jpeg" {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82})
	} else {
		err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, img)
	}
	return buf.Bytes(), err
}

// orient turns src upright for an EXIF orientation value.
func orient(src *image.RGBA, orientation int) *image.RGBA {
	if orientation < 2 || orientation > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			var sx, sy int
			switch orientation {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			si := src.PixOffset(sx, sy)
			di := dst.PixOffset(x, y)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}

// jpegFileOrientation returns the EXIF orientation of a JPEG that
// sanitizeUpload has already checked, or 0 when it has none.
func jpegFileOrientation(data []byte) int {
	pos := 2
	for pos < len(data) && data[pos] == 0xff {
		// Any number of 0xff fill bytes may come before a marker.
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		if pos == len(data) {
			return 0
		}
		marker := data[pos]
		pos++
		if jpegStandalone(marker) {
			if marker == 0xd9 {
				return 0
			}
			continue
		}
		if marker == 0xda || pos+2 > len(data) {
			return 0
		}
		length := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		end := pos + length
		if length < 2 || end > len(data) {
			return 0
		}
		if marker == 0xe1 {
			if o := jpegOrientation(data[pos+2 : end]); o != 0 {
				return o
			}
		}
		pos = end
	}
	return 0
}

// attachSizes fills Sizes on items with one query.
func (s *Store) attachSizes(ctx context.Context, items []Item) error {
	if len(items) == 0 {
		return nil
	}
	index := make(map[uuid.UUID]int, len(items))
	ids := make([]uuid.UUID, len(items))
	for i := range items {
		index[items[i].ID] = i
		ids[i] = items[i].ID
		items[i].Sizes = []Size{}
	}
	rows, err := s.pool.Query(ctx, `SELECT media_id,width,height,mime,size,storage_key FROM media_sizes WHERE media_id = ANY($1) ORDER BY media_id,width`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var sz Size
		var key string
		if err := rows.Scan(&id, &sz.Width, &sz.Height, &sz.MIME, &sz.Size, &key); err != nil {
			return err
		}
		sz.URL = "/media/" + key
		i := index[id]
		items[i].Sizes = append(items[i].Sizes, sz)
	}
	return rows.Err()
}

package media

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

// halves is an image whose left half is red and right half blue.
func halves(width, height int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			c := color.RGBA{R: 255, A: 255}
			if x >= width/2 {
				c = color.RGBA{B: 255, A: 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestResizeImageWidths(t *testing.T) {
	variants, err := resizeImage(encodeJPEG(t, halves(1500, 1000)), "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	var got [][2]int
	for _, v := range variants {
		if v.mime != "image/jpeg" {
			t.Fatalf("mime = %q, want image/jpeg", v.mime)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(v.data))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Width != v.width || cfg.Height != v.height {
			t.Fatalf("encoded %dx%d, recorded %dx%d", cfg.Width, cfg.Height, v.width, v.height)
		}
		got = append(got, [2]int{v.width, v.height})
	}
	want := [][2]int{{1280, 853}, {960, 640}, {640, 427}, {320, 213}}
	if !slices.Equal(got, want) {
		t.Fatalf("sizes = %v, want %v", got, want)
	}
}

func TestResizeImageAppliesJPEGOrientation(t *testing.T) {
	raw := encodeJPEG(t, halves(1000, 500))
	// jpegEXIF sets orientation 6: shown turned a quarter clockwise, so the
	// red left half ends up on top.
	withEXIF := append(append(append([]byte{}, raw[:2]...), jpegSegment(0xe1, jpegEXIF())...), raw[2:]...)
	data, _, _, err := sanitizeUpload(withEXIF, "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	variants, err := resizeImage(data, "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if len(variants) != 1 || variants[0].width != 320 || variants[0].height != 640 {
		t.Fatalf("variants = %+v, want one 320x640", variants)
	}
	img, err := jpeg.Decode(bytes.NewReader(variants[0].data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 320 || b.Dy() != 640 {
		t.Fatalf("decoded %v, want 320x640", b)
	}
	top, bottom := color.RGBAModel.Convert(img.At(160, 40)).(color.RGBA), color.RGBAModel.Convert(img.At(160, 600)).(color.RGBA)
	if top.R < 200 || top.B > 60 || bottom.B < 200 || bottom.R > 60 {
		t.Fatalf("top = %v, bottom = %v; want red over blue", top, bottom)
	}
}

func TestResizeImageKeepsPNGAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 700, 700))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	variants, err := resizeImage(buf.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if len(variants) != 2 {
		t.Fatalf("got %d variants, want 2", len(variants))
	}
	for _, v := range variants {
		if v.mime != "image/png" {
			t.Fatalf("mime = %q, want image/png", v.mime)
		}
		if _, err := png.Decode(bytes.NewReader(v.data)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSizesJobFromUploadToDelete(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	driver := &memoryDriver{objects: map[string][]byte{}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx))
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store.SetSizeJobs(jobs)
	user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}

	var gifData bytes.Buffer
	if err := gif.Encode(&gifData, image.NewPaletted(image.Rect(0, 0, 800, 800), color.Palette{color.Black}), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, "a.gif", "", "", &gifData, 1<<22, user); err != nil {
		t.Fatalf("Create GIF: %v", err)
	}
	item, err := store.Create(ctx, "photo.jpg", "", "", bytes.NewReader(encodeJPEG(t, halves(700, 350))), 1<<22, user)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	rows, err := pool.Query(ctx, `SELECT args FROM river_job WHERE kind='media_sizes'`)
	if err != nil {
		t.Fatal(err)
	}
	args, err := pgx.CollectRows(rows, pgx.RowTo[GenerateSizesArgs])
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 1 || args[0].MediaID != item.ID {
		t.Fatalf("queued jobs = %+v, want one for %s only", args, item.ID)
	}

	worker := NewSizesWorker(pool, driver)
	job := &river.Job[GenerateSizesArgs]{Args: args[0]}
	for range 2 {
		if err := worker.Work(ctx, job); err != nil {
			t.Fatalf("Work: %v", err)
		}
	}
	got, err := store.Get(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sizes) != 2 || got.Sizes[0].Width != 320 || got.Sizes[1].Width != 640 || got.Sizes[1].Height != 320 {
		t.Fatalf("sizes = %+v, want 320 and 640x320", got.Sizes)
	}
	var keys []string
	for _, sz := range got.Sizes {
		key := sz.URL[len("/media/"):]
		if len(driver.objects[key]) == 0 {
			t.Fatalf("no object stored for %s", sz.URL)
		}
		keys = append(keys, key)
	}

	if err := store.Delete(ctx, item.ID, user); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	for _, key := range append(keys, item.StorageKey) {
		if _, ok := driver.objects[key]; ok {
			t.Fatalf("%s is still stored after Delete", key)
		}
	}
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("Work after Delete: %v", err)
	}
	for _, key := range keys {
		if _, ok := driver.objects[key]; ok {
			t.Fatalf("a job for deleted media wrote %s", key)
		}
	}
}

package media

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"gocms/api/internal/content"
)

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func filled(w, h int, at func(x, y int) color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, at(x, y))
		}
	}
	return img
}

func TestPlaceholderSolidColour(t *testing.T) {
	red := filled(40, 30, func(int, int) color.NRGBA { return color.NRGBA{255, 0, 0, 255} })
	hash, dominant := placeholder(encodePNG(t, red), "image/png")
	// Fixed vectors come from a separate port of the woltapp reference encoder
	// run on the same 32x30 grid, so they do not reuse encode83 or blurhash.
	want := "LATI:j|cfQ|c|co1fQo1fQfQfQfQ"
	if hash != want || dominant != "#ff0000" {
		t.Fatalf("placeholder = %q %q, want %q #ff0000", hash, dominant, want)
	}
}

// The public API serves only a blurhash that content.ValidBlurhash accepts.
func TestPlaceholderIsOneTheContentPackageAccepts(t *testing.T) {
	noisy := filled(40, 30, func(x, y int) color.NRGBA { return color.NRGBA{uint8(x * 97), uint8(y * 61), uint8(x * y), 255} })
	white := filled(1, 1, func(int, int) color.NRGBA { return color.NRGBA{255, 255, 255, 255} })
	for name, img := range map[string]*image.NRGBA{"noisy": noisy, "one white pixel": white} {
		if hash, _ := placeholder(encodePNG(t, img), "image/png"); !content.ValidBlurhash(hash) {
			t.Errorf("%s: ValidBlurhash(%q) = false, want true", name, hash)
		}
	}
}

func TestPlaceholderSkipsTransparencyBetweenSamples(t *testing.T) {
	// At 1024 wide only every fourth column is sampled; (1,0) is not.
	img := filled(1024, 300, func(x, y int) color.NRGBA {
		if x == 1 && y == 0 {
			return color.NRGBA{}
		}
		return color.NRGBA{10, 20, 30, 255}
	})
	if hash, dominant := placeholder(encodePNG(t, img), "image/png"); hash != "" || dominant != "" {
		t.Fatalf("placeholder = %q %q, want none for an unsampled transparent pixel", hash, dominant)
	}
}

func TestPlaceholderSkipsImagesTooLargeToDecode(t *testing.T) {
	// A uniform 12000x3333 PNG compresses to a small upload but decodes to
	// about 160 MB of RGBA, over the placeholder budget.
	big := image.NewGray(image.Rect(0, 0, 12000, 3333))
	data := encodePNG(t, &rgbView{big})
	if len(data) > 1<<20 {
		t.Fatalf("test PNG is %d bytes, want a small upload", len(data))
	}
	if hash, dominant := placeholder(data, "image/png"); hash != "" || dominant != "" {
		t.Fatalf("placeholder = %q %q, want none above the decode budget", hash, dominant)
	}
}

func TestPlaceholderBudgetsGrayPNGTransparencyExpansion(t *testing.T) {
	data := gray16TransparentPNG(t, 12000, 2793)
	if len(data) > 1<<20 {
		t.Fatalf("test PNG is %d bytes, want a small upload", len(data))
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	if cfg.ColorModel != color.Gray16Model {
		t.Fatalf("DecodeConfig color model = %v, want Gray16Model", cfg.ColorModel)
	}
	// The grayscale config estimate is 67,032,000 bytes, just under the 64 MiB
	// budget, while the tRNS expansion decodes to 268,128,000 bytes of NRGBA64.
	if estimate := int64(cfg.Width) * int64(cfg.Height) * 2; estimate >= placeholderMaxBytes {
		t.Fatalf("grayscale config estimate = %d, want under %d", estimate, placeholderMaxBytes)
	}
	if hash, dominant := placeholder(data, "image/png"); hash != "" || dominant != "" {
		t.Fatalf("placeholder = %q %q, want none above the decode budget", hash, dominant)
	}
}

func gray16TransparentPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(width))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(height))
	ihdr[8] = 16
	ihdr[9] = 0

	// Transparent gray value 1 does not occur in the zero pixels, so the
	// decoded image is opaque and only the decode budget can skip it.
	trns := make([]byte, 2)
	binary.BigEndian.PutUint16(trns, 1)

	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	row := make([]byte, 1+width*2)
	for range height {
		if _, err := zw.Write(row); err != nil {
			t.Fatalf("compress PNG row: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("finish PNG pixel data: %v", err)
	}

	out := append([]byte{}, pngSignature...)
	out = append(out, pngChunk("IHDR", ihdr)...)
	out = append(out, pngChunk("tRNS", trns)...)
	out = append(out, pngChunk("IDAT", compressed.Bytes())...)
	out = append(out, pngChunk("IEND", nil)...)
	return out
}

// rgbView makes png.Encode write an 8-bit RGB PNG from a cheap gray buffer.
type rgbView struct{ *image.Gray }

func (rgbView) ColorModel() color.Model { return color.RGBAModel }
func (v rgbView) Opaque() bool          { return true }

func TestPlaceholderDominantColourIsTheLargestArea(t *testing.T) {
	// Three quarters blue, one quarter white: the mean would be a pale blue.
	img := filled(64, 64, func(x, _ int) color.NRGBA {
		if x < 48 {
			return color.NRGBA{0, 0, 200, 255}
		}
		return color.NRGBA{255, 255, 255, 255}
	})
	hash, dominant := placeholder(encodePNG(t, img), "image/png")
	if dominant != "#0000c8" {
		t.Fatalf("dominant = %q, want #0000c8", dominant)
	}
	if want := "L=F$Z304?ZM~ogWCj[azfQfQfQfQ"; hash != want {
		t.Fatalf("hash = %q, want %q", hash, want)
	}
}

func TestPlaceholderJPEG(t *testing.T) {
	img := filled(20, 20, func(int, int) color.NRGBA { return color.NRGBA{30, 120, 60, 255} })
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	hash, dominant := placeholder(buf.Bytes(), "image/jpeg")
	if len(hash) != 28 || len(dominant) != 7 || dominant[0] != '#' {
		t.Fatalf("placeholder = %q %q", hash, dominant)
	}
}

func TestPlaceholderSkipsTransparentAndOtherImages(t *testing.T) {
	clear := filled(10, 10, func(x, _ int) color.NRGBA { return color.NRGBA{0, 0, 0, uint8(255 * (x % 2))} })
	if hash, dominant := placeholder(encodePNG(t, clear), "image/png"); hash != "" || dominant != "" {
		t.Fatalf("transparent PNG placeholder = %q %q, want none", hash, dominant)
	}
	var buf bytes.Buffer
	if err := gif.Encode(&buf, filled(4, 4, func(int, int) color.NRGBA { return color.NRGBA{9, 9, 9, 255} }), nil); err != nil {
		t.Fatal(err)
	}
	if hash, dominant := placeholder(buf.Bytes(), "image/gif"); hash != "" || dominant != "" {
		t.Fatalf("GIF placeholder = %q %q, want none", hash, dominant)
	}
	if hash, dominant := placeholder([]byte("\x89PNG\r\n\x1a\nbroken"), "image/png"); hash != "" || dominant != "" {
		t.Fatalf("broken PNG placeholder = %q %q, want none", hash, dominant)
	}
}

package media

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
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
	// 4x3 components ("L"), then the DC colour 0xff0000 after the AC scale.
	dc := string(encode83(nil, 0xff0000, 4))
	if len(hash) != 28 || hash[0] != 'L' || hash[2:6] != dc || dominant != "#ff0000" {
		t.Fatalf("placeholder = %q %q, want L?%s... #ff0000", hash, dominant, dc)
	}
}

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
	flat, _ := placeholder(encodePNG(t, filled(64, 64, func(int, int) color.NRGBA { return color.NRGBA{0, 0, 200, 255} })), "image/png")
	if len(hash) != 28 || strings.IndexByte(base83Chars, hash[1]) <= strings.IndexByte(base83Chars, flat[1]) {
		t.Fatalf("hash = %q, want a larger AC scale than the flat image's %q", hash, flat)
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

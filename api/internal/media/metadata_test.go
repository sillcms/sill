package media

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"

	"golang.org/x/image/webp"
)

const hiddenText = "hidden-text"

func gifBlock(label byte, parts ...string) []byte {
	out := []byte{0x21, label}
	for _, p := range parts {
		out = append(append(out, byte(len(p))), p...)
	}
	return append(out, 0)
}

func animatedGIF(t *testing.T) []byte {
	t.Helper()
	g := &gif.GIF{LoopCount: 3}
	for i := range 2 {
		frame := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.Transparent, color.White, color.Black})
		frame.SetColorIndex(i, i, 2)
		g.Image, g.Delay, g.Disposal = append(g.Image, frame), append(g.Delay, 7+i), append(g.Disposal, gif.DisposalBackground)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGIFKeepsOnlyTheAnimation(t *testing.T) {
	plain := animatedGIF(t)
	end := len(plain) - 1
	extra := slices.Concat(gifBlock(0xfe, hiddenText), gifBlock(0xff, "XMP DataXMP", hiddenText))
	loop := bytes.Index(plain, []byte("NETSCAPE2.0")) + 11 + 4
	for name, input := range map[string][]byte{
		"extra blocks at the end":      slices.Concat(plain[:end], extra, plain[end:]),
		"extra blocks at the start":    slices.Insert(slices.Clone(plain), loop+1, extra...),
		"text after the trailer":       append(slices.Clone(plain), hiddenText...),
		"text after the loop count":    slices.Insert(slices.Clone(plain), loop, append([]byte{byte(len(hiddenText))}, hiddenText...)...),
		"no trailer after whole block": plain[:end],
	} {
		t.Run(name, func(t *testing.T) {
			out, _, _, err := sanitizeUpload(input, "image/gif")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out, plain) {
				t.Errorf("sanitized GIF has %d bytes, want the %d of the animation alone", len(out), len(plain))
			}
		})
	}
	for name, input := range map[string][]byte{
		"cut in a frame":       plain[:end-3],
		"text without a place": slices.Concat(plain[:end], gifBlock(0x01, hiddenText), plain[end:]),
		"unknown block":        slices.Concat(plain[:end], []byte{0x42}, plain[end:]),
		"extension cut short":  slices.Concat(plain[:end], []byte{0x21}),
		"descriptor cut short": slices.Concat(plain[:end], []byte{0x2c, 0, 0}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, err := sanitizeUpload(input, "image/gif"); !errors.As(err, new(ValidationError)) {
				t.Errorf("error = %v, want a ValidationError", err)
			}
		})
	}
}

// Plain text is drawn on the picture, with the timing of the block before it.
func TestGIFKeepsTextDrawnOnThePicture(t *testing.T) {
	plain := animatedGIF(t)
	end := len(plain) - 1
	control, text := gifBlock(0xf9, "\x00\x07\x00\x00"), gifBlock(0x01, "123456789012", "shown text")
	input := slices.Concat(plain[:end], control, gifBlock(0xfe, hiddenText), text, plain[end:])
	out, _, _, err := sanitizeUpload(input, "image/gif")
	if err != nil {
		t.Fatal(err)
	}
	if want := slices.Concat(plain[:end], control, text, plain[end:]); !bytes.Equal(out, want) {
		t.Errorf("sanitized GIF has %d bytes, want the %d with the text and its timing", len(out), len(want))
	}
}

func TestJPEGKeepsOnlyPictureSegments(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	base := buf.Bytes()
	icc := jpegSegment(0xe2, []byte("ICC_PROFILE\x00\x01\x01profile"))
	kept := slices.Concat(jpegSegment(0xe0, []byte("JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00")), icc,
		jpegSegment(0xee, []byte("Adobe\x00\x64\x00\x00\x00\x00\x01")))
	input := slices.Concat(base[:2], kept)
	for _, marker := range []byte("\xe0\xe1\xe2\xe3\xe4\xe5\xe6\xe7\xe8\xe9\xea\xeb\xec\xed\xee\xef\xfe") {
		input = append(input, jpegSegment(marker, []byte(hiddenText))...)
	}
	input = append(input, base[2:]...)
	out, _, _, err := sanitizeUpload(input, "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if want := slices.Concat(base[:2], kept, base[2:]); !bytes.Equal(out, want) {
		t.Errorf("sanitized JPEG has %d bytes, want %d: the picture, JFIF, color profile and Adobe segments", len(out), len(want))
	}
}

func TestJPEGDropsTheJFIFThumbnail(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	base := buf.Bytes()
	payload := []byte("JFIF\x00\x01\x01\x00\x00\x01\x00\x01")
	payload = append(payload, 1, 1, 1, 2, 3)
	input := slices.Concat(base[:2], jpegSegment(0xe0, payload), base[2:])
	out, _, _, err := sanitizeUpload(input, "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	withoutThumbnail := append(slices.Clone(payload[:12]), 0, 0)
	want := slices.Concat(base[:2], jpegSegment(0xe0, withoutThumbnail), base[2:])
	if !bytes.Equal(out, want) {
		t.Error("sanitized JPEG keeps the JFIF thumbnail")
	}
}

func TestPNGKeepsOnlyPictureChunks(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	base := buf.Bytes()
	headerEnd := len(pngSignature) + 25
	gamma := pngChunk("gAMA", []byte{0, 0, 0xb1, 0x8f})
	input := slices.Concat(base[:headerEnd], gamma, pngChunk("caBX", []byte(hiddenText)), pngChunk("tIME", []byte("1234567")),
		pngChunk("prVt", []byte(hiddenText)), base[headerEnd:])
	out, _, _, err := sanitizeUpload(input, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if want := slices.Concat(base[:headerEnd], gamma, base[headerEnd:]); !bytes.Equal(out, want) {
		t.Errorf("sanitized PNG has %d bytes, want %d", len(out), len(want))
	}
}

func TestWebPKeepsOnlyPictureChunks(t *testing.T) {
	input := webpWithEXIF(t)
	input = append(input, webpChunk("C2PA", []byte(hiddenText))...)
	input = append(input, webpChunk("ANIM", []byte("123456"))...)
	size := len(input) - 8
	input[4], input[5] = byte(size), byte(size>>8)
	input[20] |= 0x02
	out, _, _, err := sanitizeUpload(input, "image/webp")
	if err != nil {
		t.Fatal(err)
	}
	for kind := range scanWebPChunks(t, out) {
		if kind != "VP8X" && kind != "VP8L" {
			t.Errorf("sanitized WebP keeps a %q chunk", kind)
		}
	}
	if out[20] != 0 {
		t.Errorf("VP8X flags = %#x announce chunks that are gone", out[20])
	}
	if _, err := webp.Decode(bytes.NewReader(out)); err != nil {
		t.Errorf("sanitized WebP does not decode: %v", err)
	}
}

func TestAVIFHoldsOnlyAStillImage(t *testing.T) {
	image := isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, avifInfoEntry(1, "av01", ""))
	plain := avifWithMetaBoxes(image)
	named := isoBox("infe", []byte{2, 0, 0, 0, 0, 1, 0, 0}, []byte("av01Color\x00"), isoBox("Exif", []byte(hiddenText)))
	note := isoBox("udes", []byte(hiddenText))
	size := isoBox("ispe", []byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 1})
	for name, data := range map[string][]byte{
		"uuid box":                    append(slices.Clone(plain), isoBox("uuid", []byte(hiddenText))...),
		"movie box":                   append(slices.Clone(plain), isoBox("moov", isoBox("udta", []byte(hiddenText)))...),
		"bytes after the last box":    append(slices.Clone(plain), hiddenText...),
		"second meta box":             append(slices.Clone(plain), isoBox("meta", []byte{0, 0, 0, 0}, image)...),
		"unknown box in meta":         avifWithMetaBoxes(image, isoBox("xml ", []byte(hiddenText))),
		"URI item":                    avifWithMetaBoxes(isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, isoBox("infe", []byte{2, 0, 0, 0, 0, 1, 0, 0}, []byte("uri \x00urn:x\x00")))),
		"unknown item":                avifWithMetaBoxes(isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, avifInfoEntry(1, "note", ""))),
		"box after an item name":      avifWithMetaBoxes(isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, named)),
		"second property container":   avifWithMetaBoxes(image, isoBox("iprp", isoBox("ipco", size))),
		"property that is a text":     bytes.Replace(plain, isoBox("ipco", isoBox("ispe", []byte{0, 0, 0, 0, 0, 0, 3, 32, 0, 0, 2, 88})), isoBox("ipco", note), 1),
		"damaged property box":        avifWithProperties([]byte{0, 0, 1, 0, 'i', 's', 'p', 'e'}),
		"second damaged size":         avifWithProperties(size, []byte{0, 0, 0, 4, 'i', 's', 'p', 'e'}, size),
		"size too large after others": avifWithProperties(size, isoBox("ispe", []byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0})),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, err := sanitizeUpload(data, "image/avif"); !errors.As(err, new(ValidationError)) {
				t.Errorf("error = %v, want a ValidationError", err)
			}
		})
	}

	if _, _, _, err := sanitizeUpload(avifWithProperties(size, size), "image/avif"); err != nil {
		t.Errorf("two undamaged sizes: %v", err)
	}

	// Free space keeps its size, since the file addresses its data by position.
	free := isoBox("free", []byte(hiddenText))
	padded := slices.Concat(avifWithMetaBoxes(image, free), free)
	before := bytes.Clone(padded)
	out, _, _, err := sanitizeUpload(padded, "image/avif")
	if err != nil {
		t.Fatal(err)
	}
	if want := bytes.ReplaceAll(before, []byte(hiddenText), make([]byte, len(hiddenText))); !bytes.Equal(out, want) {
		t.Error("free space is not zeroed in place")
	}
	if !bytes.Equal(padded, before) {
		t.Error("sanitizeUpload changed its input")
	}
}

func TestAVIFChecksNestedContainers(t *testing.T) {
	image := isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, avifInfoEntry(1, "av01", ""))
	note := isoBox("udes", []byte(hiddenText))
	fullBoxHeader := []byte{0, 0, 0, 0}
	containers := map[string][]byte{
		"dinf": isoBox("dinf", note),
		"iref": isoBox("iref", fullBoxHeader, note),
		"grpl": isoBox("grpl", note),
	}
	for parent, box := range containers {
		t.Run("unknown box in "+parent, func(t *testing.T) {
			if _, _, _, err := sanitizeUpload(avifWithMetaBoxes(image, box), "image/avif"); !errors.As(err, new(ValidationError)) {
				t.Errorf("error = %v, want a ValidationError", err)
			}
		})
	}

	for parent, payload := range map[string][]byte{"dinf": nil, "iref": fullBoxHeader, "grpl": nil} {
		t.Run("free space in "+parent, func(t *testing.T) {
			data := avifWithMetaBoxes(image, isoBox(parent, payload, isoBox("free", []byte(hiddenText))))
			out, _, _, err := sanitizeUpload(data, "image/avif")
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(out, []byte(hiddenText)) {
				t.Error("free space nested in " + parent + " is not zeroed")
			}
		})
	}
}

func avifWithProperties(properties ...[]byte) []byte {
	return slices.Concat(isoBox("ftyp", []byte("avif\x00\x00\x00\x00avifmif1")),
		isoBox("meta", []byte{0, 0, 0, 0}, isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, avifInfoEntry(1, "av01", "")),
			isoBox("iprp", isoBox("ipco", properties...))))
}

func TestAVIFOfManyBoxesTakesLittleMemory(t *testing.T) {
	image := isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, avifInfoEntry(1, "av01", ""))
	data := avifWithMetaBoxes(image, bytes.Repeat(isoBox("free"), 1<<17))
	if _, _, _, err := sanitizeUpload(data, "image/avif"); err != nil {
		t.Fatal(err)
	}
	result := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, _, err := sanitizeUpload(data, "image/avif"); err != nil {
				b.Fatal(err)
			}
		}
	})
	if got := result.AllocedBytesPerOp(); got > 3*int64(len(data)) {
		t.Errorf("checking %d bytes allocates %d, want at most 3 times as much", len(data), got)
	}
}

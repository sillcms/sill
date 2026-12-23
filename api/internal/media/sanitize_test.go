package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"testing"

	"golang.org/x/image/webp"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

const gpsMarker = "upload-safety-gps-secret"

func TestJPEGMetadataStripKeepsOrientation(t *testing.T) {
	input := jpegWithMetadata(t)
	inputSegments := scanJPEGSegments(t, input)
	if !bytes.Contains(inputSegments[0xe1][0], []byte(gpsMarker)) {
		t.Fatal("test JPEG does not contain GPS metadata")
	}
	if len(inputSegments[0xed]) == 0 || len(inputSegments[0xfe]) == 0 {
		t.Fatal("test JPEG does not contain IPTC and comment metadata")
	}

	out, width, height, err := sanitizeUpload(input, "image/jpeg")
	if err != nil {
		t.Fatalf("sanitizeUpload: %v", err)
	}
	if width != 1 || height != 1 {
		t.Fatalf("dimensions = %dx%d, want 1x1", width, height)
	}
	segments := scanJPEGSegments(t, out)
	if len(segments[0xe1]) != 1 || len(segments[0xed]) != 0 || len(segments[0xfe]) != 0 {
		t.Fatalf("APP1/APP13/COM counts = %d/%d/%d, want 1/0/0", len(segments[0xe1]), len(segments[0xed]), len(segments[0xfe]))
	}
	assertOrientationOnlyEXIF(t, segments[0xe1][0], 6)
	if bytes.Contains(out, []byte(gpsMarker)) {
		t.Fatal("sanitized JPEG still contains GPS metadata")
	}
	if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("sanitized JPEG does not decode: %v", err)
	}
}

func TestJPEGMetadataAfterScanIsDropped(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatalf("encode JPEG: %v", err)
	}
	base := buf.Bytes()
	if !bytes.HasSuffix(base, []byte{0xff, 0xd9}) {
		t.Fatal("test JPEG does not end with EOI")
	}
	comment := []byte("after-scan-editing-history")
	input := append([]byte{}, base[:len(base)-2]...)
	input = append(input, jpegSegment(0xfe, comment)...)
	input = append(input, 0xff, 0xd9)

	out, _, _, err := sanitizeUpload(input, "image/jpeg")
	if err != nil {
		t.Fatalf("sanitizeUpload: %v", err)
	}
	if bytes.Contains(out, comment) {
		t.Fatal("sanitized JPEG still contains post-scan comment")
	}
	if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("sanitized JPEG does not decode: %v", err)
	}
}

func TestPNGMetadataStrip(t *testing.T) {
	input := pngWithText(t)
	out, _, _, err := sanitizeUpload(input, "image/png")
	if err != nil {
		t.Fatalf("sanitizeUpload: %v", err)
	}
	chunks := scanPNGChunks(t, out)
	for _, kind := range []string{"eXIf", "tEXt", "zTXt", "iTXt"} {
		if chunks[kind] != 0 {
			t.Fatalf("sanitized PNG contains %s chunk", kind)
		}
	}
	if chunks["iCCP"] != 1 {
		t.Fatalf("iCCP count = %d, want 1", chunks["iCCP"])
	}
	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("sanitized PNG does not decode: %v", err)
	}
}

func TestWebPMetadataStrip(t *testing.T) {
	input := webpWithEXIF(t)
	if got := storage.Sniff(input); got != "image/webp" {
		t.Fatalf("test WebP sniffs as %q, want image/webp", got)
	}
	out, width, height, err := sanitizeUpload(input, "image/webp")
	if err != nil {
		t.Fatalf("sanitizeUpload: %v", err)
	}
	if width != 1 || height != 1 {
		t.Fatalf("dimensions = %dx%d, want 1x1", width, height)
	}
	chunks := scanWebPChunks(t, out)
	if len(chunks["EXIF"]) != 0 || len(chunks["XMP "]) != 0 {
		t.Fatalf("EXIF/XMP counts = %d/%d, want 0/0", len(chunks["EXIF"]), len(chunks["XMP "]))
	}
	if len(chunks["VP8X"]) != 1 {
		t.Fatalf("VP8X count = %d, want 1", len(chunks["VP8X"]))
	}
	if flags := chunks["VP8X"][0][0]; flags&(0x08|0x04) != 0 {
		t.Fatalf("VP8X flags = %#x, EXIF and XMP bits still set", flags)
	}
	if got, want := binary.LittleEndian.Uint32(out[4:8]), uint32(len(out)-8); got != want {
		t.Fatalf("RIFF size = %d, want %d", got, want)
	}
	if _, err := webp.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("sanitized WebP does not decode: %v", err)
	}
}

func TestGIFBytesUnchanged(t *testing.T) {
	var buf bytes.Buffer
	if err := gif.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatalf("encode GIF: %v", err)
	}
	input := buf.Bytes()
	out, _, _, err := sanitizeUpload(input, "image/gif")
	if err != nil {
		t.Fatalf("sanitizeUpload: %v", err)
	}
	if !bytes.Equal(out, input) {
		t.Fatal("sanitizeUpload changed GIF bytes")
	}
	if _, err := gif.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("GIF does not decode: %v", err)
	}
}

func TestOversizedImageHeaderRejected(t *testing.T) {
	for _, dimensions := range [][2]uint32{{20000, 20000}, {12001, 1}, {8000, 5001}} {
		_, _, _, err := sanitizeUpload(pngHeader(dimensions[0], dimensions[1]), "image/png")
		var validation ValidationError
		if !errors.As(err, &validation) || validation.Msg != "image dimensions are too large" {
			t.Fatalf("%dx%d error = %T %v, want dimensions ValidationError", dimensions[0], dimensions[1], err, err)
		}
	}
}

func TestUnreadableImageHeaderRejected(t *testing.T) {
	_, _, _, err := sanitizeUpload([]byte{0xff, 0xd8, 0xff}, "image/jpeg")
	var validation ValidationError
	if !errors.As(err, &validation) || validation.Msg != "invalid image" {
		t.Fatalf("error = %T %v, want invalid image ValidationError", err, err)
	}
}

func TestCreateWithIDDuplicateKeepsTheFirstObject(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	input := pngWithText(t)

	first, err := store.CreateWithID(t.Context(), id, "photo.png", "", "", nil, bytes.NewReader(input), 1<<20, &userID)
	if err != nil {
		t.Fatalf("CreateWithID: %v", err)
	}
	if _, err := store.CreateWithID(t.Context(), id, "photo.png", "", "", nil, bytes.NewReader(input), 1<<20, &userID); !db.IsUniqueViolation(err) {
		t.Fatalf("duplicate CreateWithID error = %v, want a unique violation", err)
	}
	if _, err := driver.Open(t.Context(), first.StorageKey); err != nil {
		t.Fatalf("duplicate write removed the first object: %v", err)
	}
	if len(driver.objects) != 1 {
		t.Fatalf("stored objects = %d, want the duplicate's own object removed", len(driver.objects))
	}
}

func TestCreateStoresSanitizedSizeAndChecksum(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
	userID := testdb.User(t, pool, "author")

	input := pngWithText(t)
	item, err := store.Create(t.Context(), "photo.png", "", "", nil, bytes.NewReader(input), 1<<20, &auth.User{ID: userID, Role: auth.RoleAuthor})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	stored := driver.objects[item.StorageKey]
	if len(stored) == 0 {
		t.Fatal("storage driver has no object")
	}
	if scanPNGChunks(t, stored)["tEXt"] != 0 {
		t.Fatal("stored PNG still has tEXt metadata")
	}
	if item.Size != int64(len(stored)) {
		t.Fatalf("item size = %d, stored size = %d", item.Size, len(stored))
	}
	sum := sha256.Sum256(stored)
	if item.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("item checksum does not describe stored bytes")
	}
	if item.MIME != storage.Sniff(stored) {
		t.Fatalf("item MIME = %q, stored MIME = %q", item.MIME, storage.Sniff(stored))
	}
}

type memoryDriver struct {
	objects map[string][]byte
}

func (m *memoryDriver) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.objects[key] = data
	return nil
}

func (m *memoryDriver) Open(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := m.objects[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (m *memoryDriver) Delete(_ context.Context, key string) error {
	delete(m.objects, key)
	return nil
}

func jpegWithMetadata(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatalf("encode JPEG: %v", err)
	}
	base := buf.Bytes()
	out := append([]byte{}, base[:2]...)
	out = append(out, jpegSegment(0xe1, jpegEXIF())...)
	out = append(out, jpegSegment(0xed, []byte("photoshop metadata"))...)
	out = append(out, jpegSegment(0xfe, []byte("editing history"))...)
	out = append(out, base[2:]...)
	return out
}

func jpegEXIF() []byte {
	const (
		gpsIFDOffset  = 38
		gpsDataOffset = 56
	)
	tiff := make([]byte, 0, gpsDataOffset+len(gpsMarker)+1)
	tiff = append(tiff, 'M', 'M')
	tiff = appendUint16BE(tiff, 42)
	tiff = appendUint32BE(tiff, 8)
	tiff = appendUint16BE(tiff, 2)
	tiff = appendTIFFEntry(tiff, 0x0112, 3, 1, 6<<16)
	tiff = appendTIFFEntry(tiff, 0x8825, 4, 1, gpsIFDOffset)
	tiff = appendUint32BE(tiff, 0)
	if len(tiff) != gpsIFDOffset {
		panic("bad GPS IFD offset in test fixture")
	}
	tiff = appendUint16BE(tiff, 1)
	tiff = appendTIFFEntry(tiff, 0x001b, 2, uint32(len(gpsMarker)+1), gpsDataOffset)
	tiff = appendUint32BE(tiff, 0)
	if len(tiff) != gpsDataOffset {
		panic("bad GPS data offset in test fixture")
	}
	tiff = append(tiff, gpsMarker...)
	tiff = append(tiff, 0)
	return append([]byte("Exif\x00\x00"), tiff...)
}

func jpegSegment(marker byte, payload []byte) []byte {
	segment := make([]byte, 4+len(payload))
	segment[0] = 0xff
	segment[1] = marker
	binary.BigEndian.PutUint16(segment[2:4], uint16(len(payload)+2))
	copy(segment[4:], payload)
	return segment
}

func scanJPEGSegments(t *testing.T, data []byte) map[byte][][]byte {
	t.Helper()
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		t.Fatal("test JPEG does not start with SOI")
	}
	segments := map[byte][][]byte{}
	pos := 2
	for pos < len(data) {
		if data[pos] != 0xff {
			t.Fatalf("test JPEG byte at %d is not a marker", pos)
		}
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		marker := data[pos]
		pos++
		if marker == 0xda {
			return segments
		}
		if marker == 0x01 || marker >= 0xd0 && marker <= 0xd9 {
			continue
		}
		length := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		end := pos + length
		if length < 2 || end > len(data) {
			t.Fatalf("test JPEG segment %#x is truncated", marker)
		}
		segments[marker] = append(segments[marker], data[pos+2:end])
		pos = end
	}
	return segments
}

func assertOrientationOnlyEXIF(t *testing.T, payload []byte, orientation int) {
	t.Helper()
	if len(payload) != 32 || !bytes.Equal(payload[:6], []byte("Exif\x00\x00")) {
		t.Fatalf("EXIF payload length/prefix = %d/%q", len(payload), payload[:min(len(payload), 6)])
	}
	tiff := payload[6:]
	if string(tiff[:2]) != "MM" || binary.BigEndian.Uint16(tiff[2:4]) != 42 || binary.BigEndian.Uint32(tiff[4:8]) != 8 {
		t.Fatal("EXIF does not contain a minimal big-endian TIFF header")
	}
	if binary.BigEndian.Uint16(tiff[8:10]) != 1 {
		t.Fatalf("IFD entry count = %d, want 1", binary.BigEndian.Uint16(tiff[8:10]))
	}
	entry := tiff[10:22]
	if binary.BigEndian.Uint16(entry[0:2]) != 0x0112 || binary.BigEndian.Uint16(entry[2:4]) != 3 ||
		binary.BigEndian.Uint32(entry[4:8]) != 1 || binary.BigEndian.Uint16(entry[8:10]) != uint16(orientation) {
		t.Fatalf("IFD entry is not Orientation %d", orientation)
	}
	if binary.BigEndian.Uint32(tiff[22:26]) != 0 {
		t.Fatal("EXIF links another IFD")
	}
}

func pngWithText(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	base := buf.Bytes()
	firstEnd := len(pngSignature) + 12 + int(binary.BigEndian.Uint32(base[len(pngSignature):len(pngSignature)+4]))
	out := append([]byte{}, base[:firstEnd]...)
	out = append(out, pngChunk("tEXt", []byte("author\x00"+gpsMarker))...)
	out = append(out, pngChunk("iCCP", []byte("profile"))...)
	out = append(out, base[firstEnd:]...)
	return out
}

func pngHeader(width, height uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8
	ihdr[9] = 2
	out := append([]byte{}, pngSignature...)
	out = append(out, pngChunk("IHDR", ihdr)...)
	out = append(out, pngChunk("IEND", nil)...)
	return out
}

func pngChunk(kind string, payload []byte) []byte {
	chunk := make([]byte, 12+len(payload))
	binary.BigEndian.PutUint32(chunk[0:4], uint32(len(payload)))
	copy(chunk[4:8], kind)
	copy(chunk[8:], payload)
	binary.BigEndian.PutUint32(chunk[8+len(payload):], crc32.ChecksumIEEE(chunk[4:8+len(payload)]))
	return chunk
}

func scanPNGChunks(t *testing.T, data []byte) map[string]int {
	t.Helper()
	if len(data) < len(pngSignature) || !bytes.Equal(data[:len(pngSignature)], pngSignature) {
		t.Fatal("test PNG has a bad signature")
	}
	chunks := map[string]int{}
	pos := len(pngSignature)
	for pos < len(data) {
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		end := pos + 12 + int(length)
		if end > len(data) {
			t.Fatalf("test PNG chunk at %d is truncated", pos)
		}
		kind := string(data[pos+4 : pos+8])
		chunks[kind]++
		pos = end
		if kind == "IEND" {
			return chunks
		}
	}
	t.Fatal("test PNG has no IEND")
	return nil
}

func webpWithEXIF(t *testing.T) []byte {
	t.Helper()
	simple, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	if err != nil {
		t.Fatalf("decode WebP fixture: %v", err)
	}
	if len(simple) < 20 || string(simple[12:16]) != "VP8L" {
		t.Fatal("WebP fixture is not simple lossless")
	}
	vp8lSize := int(binary.LittleEndian.Uint32(simple[16:20]))
	if len(simple) < 20+vp8lSize {
		t.Fatal("WebP fixture is truncated")
	}
	vp8l := simple[20 : 20+vp8lSize]
	vp8x := make([]byte, 10)
	vp8x[0] = 0x08 | 0x04
	body := append([]byte{}, webpChunk("VP8X", vp8x)...)
	body = append(body, webpChunk("VP8L", vp8l)...)
	body = append(body, webpChunk("EXIF", []byte("II*\x00"+gpsMarker))...)
	body = append(body, webpChunk("XMP ", []byte("<xmp>"+gpsMarker+"</xmp>"))...)
	out := make([]byte, 12)
	copy(out[:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(4+len(body)))
	copy(out[8:12], "WEBP")
	return append(out, body...)
}

func webpChunk(kind string, payload []byte) []byte {
	chunk := make([]byte, 8+len(payload)+len(payload)%2)
	copy(chunk[:4], kind)
	binary.LittleEndian.PutUint32(chunk[4:8], uint32(len(payload)))
	copy(chunk[8:], payload)
	return chunk
}

func scanWebPChunks(t *testing.T, data []byte) map[string][][]byte {
	t.Helper()
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatal("test WebP has a bad RIFF header")
	}
	chunks := map[string][][]byte{}
	pos := 12
	for pos < len(data) {
		if len(data)-pos < 8 {
			t.Fatalf("test WebP chunk at %d is truncated", pos)
		}
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payloadEnd := pos + 8 + size
		end := payloadEnd + size%2
		if end > len(data) {
			t.Fatalf("test WebP chunk %q is truncated", data[pos:pos+4])
		}
		kind := string(data[pos : pos+4])
		chunks[kind] = append(chunks[kind], data[pos+8:payloadEnd])
		pos = end
	}
	return chunks
}

func appendUint16BE(data []byte, value uint16) []byte {
	return binary.BigEndian.AppendUint16(data, value)
}

func appendUint32BE(data []byte, value uint32) []byte {
	return binary.BigEndian.AppendUint32(data, value)
}

func appendTIFFEntry(data []byte, tag, typ uint16, count, value uint32) []byte {
	data = appendUint16BE(data, tag)
	data = appendUint16BE(data, typ)
	data = appendUint32BE(data, count)
	return appendUint32BE(data, value)
}

func TestJPEGOrientationReadsLittleEndianEXIF(t *testing.T) {
	tiff := make([]byte, 0, 26)
	tiff = append(tiff, 'I', 'I')
	tiff = binary.LittleEndian.AppendUint16(tiff, 42)
	tiff = binary.LittleEndian.AppendUint32(tiff, 8)
	tiff = binary.LittleEndian.AppendUint16(tiff, 1)
	tiff = binary.LittleEndian.AppendUint16(tiff, 0x0112)
	tiff = binary.LittleEndian.AppendUint16(tiff, 3)
	tiff = binary.LittleEndian.AppendUint32(tiff, 1)
	tiff = binary.LittleEndian.AppendUint16(tiff, 6)
	tiff = append(tiff, 0, 0)
	tiff = binary.LittleEndian.AppendUint32(tiff, 0)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	if got := jpegOrientation(payload); got != 6 {
		t.Fatalf("jpegOrientation = %d, want 6", got)
	}
}

func TestBytesAfterTheImageAreDropped(t *testing.T) {
	trailer := []byte("trailing " + gpsMarker)
	for _, tc := range []struct {
		mime  string
		input []byte
	}{
		{"image/jpeg", jpegWithMetadata(t)},
		{"image/png", pngWithText(t)},
		{"image/webp", webpWithEXIF(t)},
	} {
		clean, _, _, err := sanitizeUpload(tc.input, tc.mime)
		if err != nil {
			t.Fatalf("%s: %v", tc.mime, err)
		}
		out, _, _, err := sanitizeUpload(append(append([]byte{}, tc.input...), trailer...), tc.mime)
		if err != nil {
			t.Fatalf("%s with trailing bytes: %v", tc.mime, err)
		}
		if !bytes.Equal(out, clean) {
			t.Fatalf("%s kept %d bytes after the image", tc.mime, len(out)-len(clean))
		}
	}
}

func TestWebPCanvasMustMatchItsFrame(t *testing.T) {
	input := webpWithEXIF(t)
	chunks := scanWebPChunks(t, input)
	vp8x := chunks["VP8X"][0]
	vp8x[4], vp8x[7] = 1, 1 // canvas 2x2, frame 1x1
	if _, _, _, err := sanitizeUpload(input, "image/webp"); err == nil {
		t.Fatal("a VP8X canvas that disagrees with the frame was accepted")
	}
}

func fuzzMarkupUpload(data []byte) bool {
	prefix := strings.ToLower(string(data[:min(len(data), 256)]))
	prefix = strings.TrimSpace(prefix)
	return strings.HasPrefix(prefix, "<svg") || strings.HasPrefix(prefix, "<html") ||
		strings.HasPrefix(prefix, "<!doctype html") || strings.HasPrefix(prefix, "<script")
}

func FuzzSanitizeUpload(f *testing.F) {
	t := &testing.T{}
	for _, seed := range [][]byte{jpegWithMetadata(t), pngWithText(t), webpWithEXIF(t), []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`), []byte("<!doctype html><script>alert(1)</script>")} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		mime := storage.Sniff(data)
		if fuzzMarkupUpload(data) {
			if _, ok := allowed[mime]; ok {
				t.Fatalf("markup upload sniffs as allowed type %q", mime)
			}
			return
		}
		if _, ok := allowed[mime]; !ok {
			return
		}
		out, width, height, err := sanitizeUpload(data, mime)
		if err != nil {
			return
		}
		if len(out) > len(data)+36 {
			t.Fatalf("output grew from %d to %d bytes", len(data), len(out))
		}
		if storage.Sniff(out) != mime {
			t.Fatalf("output sniffs as %q, input as %q", storage.Sniff(out), mime)
		}
		if mime == "image/gif" || width == 0 {
			return
		}
		if mime == "image/webp" {
			if _, err := webp.DecodeConfig(bytes.NewReader(out)); err != nil {
				t.Fatalf("accepted WebP has no readable header: %v", err)
			}
			return
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
		if err != nil || cfg.Width != width || cfg.Height != height {
			t.Fatalf("accepted %s reads back as %+v, %v; want %dx%d", mime, cfg, err, width, height)
		}
	})
}

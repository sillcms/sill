package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

func isoBox(kind string, payload ...[]byte) []byte {
	size := 8
	for _, p := range payload {
		size += len(p)
	}
	out := binary.BigEndian.AppendUint32(nil, uint32(size))
	out = append(out, kind...)
	for _, p := range payload {
		out = append(out, p...)
	}
	return out
}

func avifWithSize(width, height uint32) []byte {
	fullBoxHeader := []byte{0, 0, 0, 0}
	ispe := binary.BigEndian.AppendUint32(append([]byte{}, fullBoxHeader...), width)
	ispe = binary.BigEndian.AppendUint32(ispe, height)
	ftyp := isoBox("ftyp", []byte("avif\x00\x00\x00\x00avifmif1"))
	meta := isoBox("meta", fullBoxHeader, isoBox("hdlr", fullBoxHeader, make([]byte, 20)),
		isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, avifInfoEntry(1, "av01", "")), isoBox("iprp", isoBox("ipco", isoBox("ispe", ispe))))
	return append(append(ftyp, meta...), isoBox("mdat", []byte{1, 2, 3})...)
}

func avifInfoEntry(id uint16, itemType, contentType string) []byte {
	payload := []byte{2, 0, 0, 0}
	payload = binary.BigEndian.AppendUint16(payload, id)
	payload = binary.BigEndian.AppendUint16(payload, 0)
	payload = append(payload, itemType...)
	payload = append(payload, 0)
	if itemType == "mime" {
		payload = append(payload, contentType...)
		payload = append(payload, 0)
	}
	return isoBox("infe", payload)
}

func avifWithItemTypes(entries ...[]byte) []byte {
	count := binary.BigEndian.AppendUint32([]byte{1, 0, 0, 0}, uint32(len(entries)))
	return avifWithMetaBoxes(isoBox("iinf", append([][]byte{count}, entries...)...))
}

func avifWithMetaBoxes(boxes ...[]byte) []byte {
	fullBoxHeader := []byte{0, 0, 0, 0}
	ispe := binary.BigEndian.AppendUint32(append([]byte{}, fullBoxHeader...), 800)
	ispe = binary.BigEndian.AppendUint32(ispe, 600)
	ftyp := isoBox("ftyp", []byte("avif\x00\x00\x00\x00avifmif1"))
	meta := isoBox("meta", fullBoxHeader, isoBox("hdlr", fullBoxHeader, make([]byte, 20)),
		bytes.Join(boxes, nil), isoBox("iprp", isoBox("ipco", isoBox("ispe", ispe))))
	return append(append(ftyp, meta...), isoBox("mdat", []byte{1, 2, 3})...)
}

func avifWithMetadata(itemType, contentType string) []byte {
	return avifWithItemTypes(avifInfoEntry(1, "av01", ""), avifInfoEntry(2, itemType, contentType))
}

func TestAVIFDimensionsChecked(t *testing.T) {
	out, _, _, err := sanitizeUpload(avifWithSize(800, 600), "image/avif")
	if err != nil || len(out) == 0 {
		t.Fatalf("800x600 AVIF: %v", err)
	}
	for _, dimensions := range [][2]uint32{{20000, 20000}, {12001, 1}, {8000, 5001}} {
		_, _, _, err := sanitizeUpload(avifWithSize(dimensions[0], dimensions[1]), "image/avif")
		var validation ValidationError
		if !errors.As(err, &validation) || validation.Msg != "image dimensions are too large" {
			t.Fatalf("%dx%d AVIF error = %T %v, want dimensions ValidationError", dimensions[0], dimensions[1], err, err)
		}
	}
}

func TestAVIFWithoutImageSizeRejected(t *testing.T) {
	data := isoBox("ftyp", []byte("avif\x00\x00\x00\x00avifmif1"))
	_, _, _, err := sanitizeUpload(data, "image/avif")
	var validation ValidationError
	if !errors.As(err, &validation) || validation.Msg != "invalid image" {
		t.Fatalf("error = %T %v, want invalid image ValidationError", err, err)
	}
}

func TestAVIFWithEmbeddedMetadataRejected(t *testing.T) {
	for _, tc := range []struct {
		name        string
		itemType    string
		contentType string
	}{
		{"Exif item", "Exif", ""},
		{"XMP mime item", "mime", "application/rdf+xml"},
		{"opaque mime item", "mime", "application/octet-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := sanitizeUpload(avifWithMetadata(tc.itemType, tc.contentType), "image/avif")
			var validation ValidationError
			if !errors.As(err, &validation) || !strings.Contains(validation.Msg, "metadata") {
				t.Fatalf("error = %T %v, want a metadata ValidationError", err, err)
			}
		})
	}

	if _, _, _, err := sanitizeUpload(avifWithItemTypes(avifInfoEntry(1, "av01", "")), "image/avif"); err != nil {
		t.Fatalf("AVIF without metadata: %v", err)
	}
}

func TestAVIFItemTableMustBeWhole(t *testing.T) {
	iinf16 := func(count uint16, body ...[]byte) []byte {
		head := binary.BigEndian.AppendUint16([]byte{0, 0, 0, 0}, count)
		return isoBox("iinf", append([][]byte{head}, body...)...)
	}
	iinf32 := func(count uint32, body ...[]byte) []byte {
		head := binary.BigEndian.AppendUint32([]byte{1, 0, 0, 0}, count)
		return isoBox("iinf", append([][]byte{head}, body...)...)
	}
	image, exif := avifInfoEntry(1, "av01", ""), avifInfoEntry(2, "Exif", "")
	// Version 3 entries carry a 32-bit item ID.
	image3 := isoBox("infe", []byte{3, 0, 0, 0, 0, 1, 0, 0, 0, 0}, []byte("av01Color\x00"))
	hidden := isoBox("infe", []byte{2, 0, 0, 1, 0, 3, 0, 0}, []byte("av01Alpha\x00"))
	size := isoBox("ispe", []byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 1})
	properties := isoBox("iprp", isoBox("ipco", size))
	tooLong := append([]byte{0, 0, 1, 0}, "infe"...)
	toEnd := append([]byte{0, 0, 0, 0}, image[4:]...)

	for name, box := range map[string][]byte{
		"no table":                       nil,
		"two tables":                     append(iinf16(1, image), iinf16(1, image)...),
		"16-bit count above entries":     iinf16(2, image),
		"32-bit count above entries":     iinf32(2, image),
		"16-bit count below entries":     iinf16(1, image, hidden),
		"32-bit count below entries":     iinf32(1, image, hidden),
		"count of zero with an entry":    iinf32(0, image),
		"unknown table version":          isoBox("iinf", []byte{2, 0, 0, 0, 0, 0, 0, 1}, image),
		"count cut short":                isoBox("iinf", []byte{1, 0, 0, 0, 0, 0, 0}),
		"trailing bytes":                 iinf32(1, image, []byte{0, 0, 0}),
		"broken entry before Exif":       iinf32(2, image, tooLong, exif),
		"entry open to the end":          iinf32(1, toEnd, exif),
		"broken box before the table":    bytes.Join([][]byte{properties, tooLong, iinf32(2, image, exif)}, nil),
		"URI item without its URI type":  iinf32(1, avifInfoEntry(1, "uri ", "")),
		"entry that is not an infe":      iinf32(1, isoBox("free", exif)),
		"version 2 without an item name": iinf32(1, isoBox("infe", []byte{2, 0, 0, 0, 0, 1, 0, 0}, []byte("av01"))),
		"version 3 without an item name": iinf32(1, isoBox("infe", []byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 0}, []byte("av01"))),
		"item name without its end":      iinf32(1, isoBox("infe", []byte{2, 0, 0, 0, 0, 1, 0, 0}, []byte("av01Color"))),
		"item type cut short":            iinf32(1, isoBox("infe", []byte{2, 0, 0, 0, 0, 1, 0, 0}, []byte("av0"))),
	} {
		t.Run(name, func(t *testing.T) {
			_, _, _, err := sanitizeUpload(avifWithMetaBoxes(box), "image/avif")
			var validation ValidationError
			if !errors.As(err, &validation) || validation.Msg != "invalid image" {
				t.Fatalf("error = %T %v, want invalid image ValidationError", err, err)
			}
		})
	}

	for name, box := range map[string][]byte{
		"16-bit count, several items": iinf16(3, image, image3, hidden),
		"32-bit count, several items": iinf32(3, image, image3, hidden),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, err := sanitizeUpload(avifWithMetaBoxes(box), "image/avif"); err != nil {
				t.Fatalf("whole item table: %v", err)
			}
		})
	}
}

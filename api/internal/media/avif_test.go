package media

import (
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
	meta := isoBox("meta", fullBoxHeader, isoBox("hdlr", fullBoxHeader, make([]byte, 20)), isoBox("iprp", isoBox("ipco", isoBox("ispe", ispe))))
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
	fullBoxHeader := []byte{0, 0, 0, 0}
	ispe := binary.BigEndian.AppendUint32(append([]byte{}, fullBoxHeader...), 800)
	ispe = binary.BigEndian.AppendUint32(ispe, 600)
	count := binary.BigEndian.AppendUint32([]byte{1, 0, 0, 0}, uint32(len(entries)))
	infoParts := append([][]byte{count}, entries...)
	ftyp := isoBox("ftyp", []byte("avif\x00\x00\x00\x00avifmif1"))
	meta := isoBox("meta", fullBoxHeader, isoBox("hdlr", fullBoxHeader, make([]byte, 20)),
		isoBox("iinf", infoParts...), isoBox("iprp", isoBox("ipco", isoBox("ispe", ispe))))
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

package media

import (
	"encoding/binary"
	"errors"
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

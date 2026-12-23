package media

import (
	"bytes"
	"encoding/binary"
)

// checkAVIF reads every image spatial extent (ispe) property of an AVIF file.
// Decoders size their buffers from these, and a grid image or auxiliary image
// carries its own, so each one must be within the limits.
func checkAVIF(data []byte) error {
	meta, ok := isoChild(data, "meta")
	if !ok || len(meta) < 4 {
		return ValidationError{Msg: "invalid image", Field: "file"}
	}
	if has, malformed := avifHasMetadata(meta[4:]); malformed {
		return ValidationError{Msg: "invalid image", Field: "file"}
	} else if has {
		return ValidationError{Msg: "AVIF files with embedded metadata are not supported", Field: "file"}
	}
	iprp, ok := isoChild(meta[4:], "iprp")
	if !ok {
		return ValidationError{Msg: "invalid image", Field: "file"}
	}
	ipco, ok := isoChild(iprp, "ipco")
	if !ok {
		return ValidationError{Msg: "invalid image", Field: "file"}
	}
	found := false
	for kind, payload := range isoBoxes(ipco) {
		if kind != "ispe" {
			continue
		}
		if len(payload) < 12 {
			return ValidationError{Msg: "invalid image", Field: "file"}
		}
		width := binary.BigEndian.Uint32(payload[4:8])
		height := binary.BigEndian.Uint32(payload[8:12])
		if width < 1 || height < 1 {
			return ValidationError{Msg: "invalid image", Field: "file"}
		}
		if tooLarge(int(width), int(height)) {
			return ValidationError{Msg: "image dimensions are too large", Field: "file"}
		}
		found = true
	}
	if !found {
		return ValidationError{Msg: "invalid image", Field: "file"}
	}
	return nil
}

// avifHasMetadata reports whether an item information box declares embedded
// metadata. Exif is a typed item; XMP and other out-of-band data are MIME
// items, so every MIME item is refused rather than trying to judge its bytes.
// A damaged box is malformed, because the entries after it cannot be read, and
// so is a file without exactly one item table.
func avifHasMetadata(children []byte) (has bool, malformed bool) {
	boxes, ok := wholeISOBoxes(children)
	if !ok {
		return false, true
	}
	tables := 0
	for _, box := range boxes {
		if box.kind != "iinf" {
			continue
		}
		tables++
		tableHas, malformed := iinfHasMetadata(box.payload)
		if malformed {
			return false, true
		}
		has = has || tableHas
	}
	return has, tables != 1
}

func iinfHasMetadata(data []byte) (has bool, malformed bool) {
	if len(data) < 4 {
		return false, true
	}
	version, data := data[0], data[4:]
	var count uint32
	switch {
	case version == 0 && len(data) >= 2:
		count, data = uint32(binary.BigEndian.Uint16(data)), data[2:]
	case version == 1 && len(data) >= 4:
		count, data = binary.BigEndian.Uint32(data), data[4:]
	default:
		return false, true
	}
	entries, ok := wholeISOBoxes(data)
	if !ok || uint64(len(entries)) != uint64(count) {
		return false, true
	}
	for _, entry := range entries {
		if entry.kind != "infe" {
			return false, true
		}
		entryHas, entryMalformed := infeHasMetadata(entry.payload)
		if entryMalformed {
			return false, true
		}
		has = has || entryHas
	}
	return has, false
}

func infeHasMetadata(data []byte) (has bool, malformed bool) {
	if len(data) < 4 {
		return false, true
	}
	pos := 4
	switch data[0] {
	case 2:
		pos += 2
	case 3:
		pos += 4
	default:
		return false, true
	}
	pos += 2
	if len(data) < pos+4 {
		return false, true
	}
	itemType := string(data[pos : pos+4])
	// The item name follows the type, then a content type for a MIME item or a
	// URI type for a URI item. Each ends in a zero byte.
	texts := 1
	if itemType == "mime" || itemType == "uri " {
		texts = 2
	}
	if bytes.Count(data[pos+4:], []byte{0}) < texts {
		return false, true
	}
	return itemType == "Exif" || itemType == "mime", false
}

type isoBoxData struct {
	kind    string
	payload []byte
}

// wholeISOBoxes returns the boxes nested in data, or false when data is not
// made up entirely of whole boxes. A size of 0 (to the end of the file) is
// only valid for a top-level box, so it is refused too.
func wholeISOBoxes(data []byte) ([]isoBoxData, bool) {
	var boxes []isoBoxData
	for len(data) > 0 {
		kind, payload, rest, ok := nextISOBox(data)
		if !ok || binary.BigEndian.Uint32(data) == 0 {
			return nil, false
		}
		boxes = append(boxes, isoBoxData{kind, payload})
		data = rest
	}
	return boxes, true
}

func isoChild(data []byte, want string) ([]byte, bool) {
	for kind, payload := range isoBoxes(data) {
		if kind == want {
			return payload, true
		}
	}
	return nil, false
}

// isoBoxes yields the type and payload of each ISO BMFF box in data, stopping
// at the first malformed box.
func isoBoxes(data []byte) func(func(string, []byte) bool) {
	return func(yield func(string, []byte) bool) {
		for {
			kind, payload, rest, ok := nextISOBox(data)
			if !ok || !yield(kind, payload) {
				return
			}
			data = rest
		}
	}
}

// nextISOBox splits the first ISO BMFF box off data. It returns false when
// data does not start with a whole box.
func nextISOBox(data []byte) (kind string, payload, rest []byte, ok bool) {
	if len(data) < 8 {
		return "", nil, nil, false
	}
	size := uint64(binary.BigEndian.Uint32(data[0:4]))
	header := uint64(8)
	switch size {
	case 0:
		size = uint64(len(data))
	case 1:
		if len(data) < 16 {
			return "", nil, nil, false
		}
		size = binary.BigEndian.Uint64(data[8:16])
		header = 16
	}
	if size < header || size > uint64(len(data)) {
		return "", nil, nil, false
	}
	return string(data[4:8]), data[header:size], data[size:], true
}

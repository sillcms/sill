package media

import "encoding/binary"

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
func avifHasMetadata(children []byte) (has bool, malformed bool) {
	for kind, payload := range isoBoxes(children) {
		if kind != "iinf" {
			continue
		}
		has, malformed = iinfHasMetadata(payload)
		if has || malformed {
			return has, malformed
		}
	}
	return false, false
}

func iinfHasMetadata(data []byte) (bool, bool) {
	if len(data) < 6 {
		return false, true
	}
	pos := 4
	if data[0] == 0 {
		pos += 2
	} else {
		pos += 4
	}
	if len(data) < pos {
		return false, true
	}
	for kind, payload := range isoBoxes(data[pos:]) {
		if kind != "infe" {
			continue
		}
		has, malformed := infeHasMetadata(payload)
		if has || malformed {
			return has, malformed
		}
	}
	return false, false
}

func infeHasMetadata(data []byte) (bool, bool) {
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
	return itemType == "Exif" || itemType == "mime", false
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
		for len(data) >= 8 {
			size := uint64(binary.BigEndian.Uint32(data[0:4]))
			kind := string(data[4:8])
			header := uint64(8)
			switch size {
			case 0:
				size = uint64(len(data))
			case 1:
				if len(data) < 16 {
					return
				}
				size = binary.BigEndian.Uint64(data[8:16])
				header = 16
			}
			if size < header || size > uint64(len(data)) {
				return
			}
			if !yield(kind, data[header:size]) {
				return
			}
			data = data[size:]
		}
	}
}

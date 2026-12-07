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

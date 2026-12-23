package media

import (
	"bytes"
	"encoding/binary"
)

var (
	errInvalidAVIF  = ValidationError{Msg: "invalid image", Field: "file"}
	errAVIFMetadata = ValidationError{Msg: "AVIF files with embedded metadata are not supported", Field: "file"}
)

// cleanAVIF returns the file with its padding zeroed, or an error unless it
// holds nothing but a still image. Other parts are refused instead of removed:
// the file addresses its image data by position, so nothing in it can move.
func cleanAVIF(data []byte) ([]byte, error) {
	out := bytes.Clone(data)
	c := avifCleaner{seen: map[string]bool{}}
	if err := c.boxes(out, "", true); err != nil {
		return nil, err
	}
	if !c.seen["iinf"] || !c.sized {
		return nil, errInvalidAVIF
	}
	return out, nil
}

// avifBoxes lists the boxes a still image needs, by the box that holds them. A
// true value marks one that may appear once.
var avifBoxes = map[string]map[string]bool{
	"": {"ftyp": true, "meta": true, "mdat": false},
	"meta": {"hdlr": true, "pitm": true, "iloc": true, "iinf": true, "iref": true, "iprp": true,
		"idat": true, "dinf": true, "grpl": true},
	"iprp": {"ipco": true, "ipma": false},
	"ipco": {"ispe": false, "pixi": false, "pasp": false, "av1C": false, "colr": false, "irot": false,
		"imir": false, "clap": false, "auxC": false, "a1op": false, "a1lx": false, "lsel": false,
		"clli": false, "mdcv": false, "cclv": false, "amve": false, "reve": false, "ndwt": false, "rloc": false},
	"dinf": {},
	"iref": {"dimg": false, "auxl": false},
	"grpl": {},
}

type avifCleaner struct {
	// seen holds the boxes met so far that may appear once.
	seen map[string]bool
	// sized is set once the size of an image was read.
	sized bool
}

// boxes checks the boxes in data, which parent holds, and zeroes the content of
// free space among them. Only the last box of the file may have the size 0, which
// means up to the end.
func (c *avifCleaner) boxes(data []byte, parent string, topLevel bool) error {
	for len(data) > 0 {
		kind, payload, rest, ok := nextISOBox(data)
		if !ok || !topLevel && binary.BigEndian.Uint32(data) == 0 {
			return errInvalidAVIF
		}
		data = rest
		if kind == "free" || kind == "skip" {
			clear(payload)
			continue
		}
		once, known := avifBoxes[parent][kind]
		if !known {
			return errAVIFMetadata
		}
		if once {
			if c.seen[kind] {
				return errInvalidAVIF
			}
			c.seen[kind] = true
		}
		var err error
		switch kind {
		case "meta":
			if len(payload) < 4 {
				return errInvalidAVIF
			}
			err = c.boxes(payload[4:], kind, false)
		case "iprp", "ipco", "dinf", "grpl":
			err = c.boxes(payload, kind, false)
		case "iref":
			if len(payload) < 4 {
				return errInvalidAVIF
			}
			err = c.boxes(payload[4:], kind, false)
		case "iinf":
			err = checkAVIFItems(payload)
		case "ispe":
			c.sized = true
			err = checkAVIFSize(payload)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// checkAVIFSize checks an image spatial extent. Decoders size their buffers from
// these, and a grid image or auxiliary image carries its own, so each one must be
// within the limits.
func checkAVIFSize(payload []byte) error {
	if len(payload) != 12 {
		return errInvalidAVIF
	}
	width, height := binary.BigEndian.Uint32(payload[4:8]), binary.BigEndian.Uint32(payload[8:12])
	if width < 1 || height < 1 {
		return errInvalidAVIF
	}
	if tooLarge(int(width), int(height)) {
		return ValidationError{Msg: "image dimensions are too large", Field: "file"}
	}
	return nil
}

// checkAVIFItems checks the item information box: the declared count must be
// the entries it holds, and each must describe a part of the image.
func checkAVIFItems(data []byte) error {
	if len(data) < 4 {
		return errInvalidAVIF
	}
	version, data := data[0], data[4:]
	var count uint64
	switch {
	case version == 0 && len(data) >= 2:
		count, data = uint64(binary.BigEndian.Uint16(data)), data[2:]
	case version == 1 && len(data) >= 4:
		count, data = uint64(binary.BigEndian.Uint32(data)), data[4:]
	default:
		return errInvalidAVIF
	}
	metadata := false
	for len(data) > 0 {
		kind, payload, rest, ok := nextISOBox(data)
		if !ok || binary.BigEndian.Uint32(data) == 0 || kind != "infe" || count == 0 {
			return errInvalidAVIF
		}
		isImage, ok := avifImageItem(payload)
		if !ok {
			return errInvalidAVIF
		}
		metadata = metadata || !isImage
		data = rest
		count--
	}
	if count != 0 {
		return errInvalidAVIF
	}
	if metadata {
		return errAVIFMetadata
	}
	return nil
}

// avifImageItem reports whether an item information entry describes a part of
// the image rather than data that travels with it. ok is false for a damaged one.
func avifImageItem(data []byte) (isImage, ok bool) {
	if len(data) < 4 {
		return false, false
	}
	pos := 4
	switch data[0] {
	case 2:
		pos += 2
	case 3:
		pos += 4
	default:
		return false, false
	}
	pos += 2
	if len(data) < pos+4 {
		return false, false
	}
	itemType, texts := string(data[pos:pos+4]), data[pos+4:]
	_, after, ended := bytes.Cut(texts, []byte{0})
	if !ended {
		return false, false
	}
	switch itemType {
	case "av01", "grid", "iden", "iovl", "tmap":
		// Nothing but padding may follow the item name.
		return len(bytes.Trim(after, "\x00")) == 0, true
	case "mime", "uri ":
		// A second text names the content type or the URI type.
		return false, bytes.IndexByte(after, 0) >= 0
	}
	return false, true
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

package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	"golang.org/x/image/webp"
)

const (
	maxImageSide   = 12000
	maxImagePixels = 40000000
)

var errInvalidImage = errors.New("invalid image")

func sanitizeUpload(data []byte, mime string) ([]byte, int, int, error) {
	var cfg image.Config
	var err error
	switch mime {
	case "image/jpeg", "image/png", "image/gif":
		cfg, _, err = image.DecodeConfig(bytes.NewReader(data))
	case "image/webp":
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	case "image/avif":
		out, err := cleanAVIF(data)
		return out, 0, 0, err
	default:
		return data, 0, 0, nil
	}
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return nil, 0, 0, ValidationError{Msg: "invalid image", Field: "file"}
	}
	if tooLarge(cfg.Width, cfg.Height) {
		return nil, 0, 0, ValidationError{Msg: "image dimensions are too large", Field: "file"}
	}

	var out []byte
	switch mime {
	case "image/jpeg":
		out, err = stripJPEG(data)
	case "image/png":
		out, err = stripPNG(data)
	case "image/webp":
		var frameWidth, frameHeight int
		out, frameWidth, frameHeight, err = stripWebP(data)
		// webp.DecodeConfig trusts the VP8X canvas, which can disagree with the frame.
		if err == nil && (frameWidth != cfg.Width || frameHeight != cfg.Height) {
			err = errInvalidImage
		}
	case "image/gif":
		out, err = stripGIF(data)
	}
	if err != nil {
		return nil, 0, 0, ValidationError{Msg: "invalid image", Field: "file"}
	}
	return out, cfg.Width, cfg.Height, nil
}

func tooLarge(width, height int) bool {
	return width > maxImageSide || height > maxImageSide || width > maxImagePixels/height
}

// stripJPEG keeps the segments that decoding the picture and its colors needs,
// and the orientation from EXIF. Every other segment is dropped.
func stripJPEG(data []byte) ([]byte, error) {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return nil, errInvalidImage
	}
	out := make([]byte, 0, len(data))
	out = append(out, data[:2]...)
	pos := 2
	orientationWritten := false
	for pos < len(data) {
		if data[pos] != 0xff {
			return nil, errInvalidImage
		}
		markerStart := pos
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		if pos == len(data) || data[pos] == 0x00 {
			return nil, errInvalidImage
		}
		marker := data[pos]
		pos++
		if jpegStandalone(marker) {
			out = append(out, data[markerStart:pos]...)
			if marker == 0xd9 {
				return out, nil
			}
			continue
		}
		if pos+2 > len(data) {
			return nil, errInvalidImage
		}
		segmentLength := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segmentLength < 2 || pos+segmentLength > len(data) {
			return nil, errInvalidImage
		}
		segmentEnd := pos + segmentLength
		payload := data[pos+2 : segmentEnd]
		if marker == 0xda {
			out = append(out, data[markerStart:segmentEnd]...)
			scanEnd, scanErr := jpegScanEnd(data, segmentEnd)
			if scanErr != nil {
				return nil, scanErr
			}
			out = append(out, data[segmentEnd:scanEnd]...)
			pos = scanEnd
			continue
		}
		if marker == 0xe0 && bytes.HasPrefix(payload, []byte("JFIF\x00")) && len(payload) >= 14 {
			// The thumbnail can still be the picture before it was cropped or redacted.
			out = append(out, data[markerStart:pos]...)
			out = append(out, 0, 16)
			out = append(out, payload[:12]...)
			out = append(out, 0, 0)
		} else if jpegKeptSegment(marker, payload) {
			out = append(out, data[markerStart:segmentEnd]...)
		} else if marker == 0xe1 && !orientationWritten {
			if orientation := jpegOrientation(payload); orientation != 0 && orientation != 1 {
				out = append(out, jpegOrientationSegment(orientation)...)
				orientationWritten = true
			}
		}
		pos = segmentEnd
	}
	return out, nil
}

func jpegKeptSegment(marker byte, payload []byte) bool {
	switch {
	case marker >= 0xc0 && marker <= 0xcf, marker >= 0xdb && marker <= 0xdf:
		// Frame headers, tables, restart interval and line count.
		return true
	case marker == 0xe2:
		return bytes.HasPrefix(payload, []byte("ICC_PROFILE\x00"))
	case marker == 0xee:
		// Says how the color channels are encoded.
		return bytes.HasPrefix(payload, []byte("Adobe"))
	}
	return false
}

func jpegStandalone(marker byte) bool {
	return marker == 0x01 || marker >= 0xd0 && marker <= 0xd9
}

func jpegScanEnd(data []byte, pos int) (int, error) {
	for pos < len(data) {
		if data[pos] != 0xff {
			pos++
			continue
		}
		if pos+1 == len(data) {
			return 0, errInvalidImage
		}
		next := data[pos+1]
		if next == 0x00 || next >= 0xd0 && next <= 0xd7 {
			pos += 2
			continue
		}
		return pos, nil
	}
	return 0, errInvalidImage
}

func jpegOrientation(payload []byte) int {
	if len(payload) < 14 || !bytes.Equal(payload[:6], []byte("Exif\x00\x00")) {
		return 0
	}
	tiff := payload[6:]
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 0
	}
	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset < 0 || ifdOffset+2 > len(tiff) {
		return 0
	}
	count := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	for i := 0; i < count; i++ {
		entry := ifdOffset + 2 + i*12
		if entry+12 > len(tiff) {
			return 0
		}
		if order.Uint16(tiff[entry:entry+2]) != 0x0112 {
			continue
		}
		if order.Uint16(tiff[entry+2:entry+4]) != 3 || order.Uint32(tiff[entry+4:entry+8]) != 1 {
			return 0
		}
		return int(order.Uint16(tiff[entry+8 : entry+10]))
	}
	return 0
}

func jpegOrientationSegment(orientation int) []byte {
	payload := make([]byte, 32)
	copy(payload[:6], "Exif\x00\x00")
	copy(payload[6:8], "MM")
	binary.BigEndian.PutUint16(payload[8:10], 42)
	binary.BigEndian.PutUint32(payload[10:14], 8)
	binary.BigEndian.PutUint16(payload[14:16], 1)
	binary.BigEndian.PutUint16(payload[16:18], 0x0112)
	binary.BigEndian.PutUint16(payload[18:20], 3)
	binary.BigEndian.PutUint32(payload[20:24], 1)
	binary.BigEndian.PutUint16(payload[24:26], uint16(orientation))

	segment := make([]byte, 0, 36)
	segment = append(segment, 0xff, 0xe1, 0, 34)
	segment = append(segment, payload...)
	return segment
}

var pngSignature = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

func stripPNG(data []byte) ([]byte, error) {
	if len(data) < len(pngSignature) || !bytes.Equal(data[:len(pngSignature)], pngSignature) {
		return nil, errInvalidImage
	}
	out := make([]byte, 0, len(data))
	out = append(out, data[:len(pngSignature)]...)
	pos := len(pngSignature)
	for pos < len(data) {
		if len(data)-pos < 8 {
			return nil, errInvalidImage
		}
		length := binary.BigEndian.Uint32(data[pos : pos+4])
		chunkEnd := uint64(pos) + 12 + uint64(length)
		if chunkEnd > uint64(len(data)) {
			return nil, errInvalidImage
		}
		end := int(chunkEnd)
		kind := string(data[pos+4 : pos+8])
		if pngKeptChunk(kind) {
			out = append(out, data[pos:end]...)
		}
		pos = end
		if kind == "IEND" {
			return out, nil
		}
	}
	return nil, errInvalidImage
}

// pngKeptChunk reports whether a chunk holds pixels, colors, pixel density or
// animation frames.
func pngKeptChunk(kind string) bool {
	switch kind {
	case "IHDR", "PLTE", "IDAT", "IEND", "tRNS",
		"cHRM", "gAMA", "iCCP", "sBIT", "sRGB", "cICP", "mDCV", "cLLI", "bKGD", "pHYs",
		"acTL", "fcTL", "fdAT":
		return true
	}
	return false
}

// stripGIF keeps the screen, the frames with their timing and the loop count.
// Text drawn over the frames is part of the picture. Comments and other
// application blocks, such as XMP, are dropped, as is whatever follows the end
// of the image.
func stripGIF(data []byte) ([]byte, error) {
	const header = 13
	if len(data) < header {
		return nil, errInvalidImage
	}
	pos := header + gifColorTable(data[10])
	if pos > len(data) {
		return nil, errInvalidImage
	}
	out := append(make([]byte, 0, len(data)), data[:pos]...)
	// A graphic control block belongs to the block after it, so it is kept or
	// dropped with that one.
	var control []byte
	for pos < len(data) {
		start := pos
		switch data[pos] {
		case 0x3b:
			return append(out, 0x3b), nil
		case 0x2c:
			if len(data)-pos < 11 {
				return nil, errInvalidImage
			}
			// The descriptor, its color table and the LZW code size.
			pos += 10 + gifColorTable(data[pos+9]) + 1
			end, ok := gifSubBlocksEnd(data, pos)
			if !ok {
				return nil, errInvalidImage
			}
			out = append(append(out, control...), data[start:end]...)
			control, pos = nil, end
		case 0x21:
			if len(data)-pos < 2 {
				return nil, errInvalidImage
			}
			end, ok := gifSubBlocksEnd(data, pos+2)
			if !ok {
				return nil, errInvalidImage
			}
			block := data[start:end]
			switch label := data[pos+1]; {
			case label == 0xf9:
				// Four bytes of timing and transparency; more is not part of the format.
				if len(block) != 8 {
					return nil, errInvalidImage
				}
				control = block
			case label == 0x01:
				// Twelve bytes of position and colors, then the text.
				if block[2] != 12 {
					return nil, errInvalidImage
				}
				out = append(append(out, control...), block...)
				control = nil
			case label == 0xff && gifLoopBlock(block):
				out = append(append(out, block[:18]...), 0)
			}
			pos = end
		default:
			return nil, errInvalidImage
		}
	}
	// Decoders accept a file that stops after a whole block without the trailer.
	return append(out, 0x3b), nil
}

func gifColorTable(flags byte) int {
	if flags&0x80 == 0 {
		return 0
	}
	return 3 << (flags&7 + 1)
}

// gifSubBlocksEnd returns the position after the sub-blocks that start at pos,
// or false when they do not end within data.
func gifSubBlocksEnd(data []byte, pos int) (int, bool) {
	for pos < len(data) {
		size := int(data[pos])
		pos++
		if size == 0 {
			return pos, true
		}
		pos += size
	}
	return 0, false
}

// gifLoopBlock reports whether an application block starts with a loop count,
// which takes its first 18 bytes.
func gifLoopBlock(block []byte) bool {
	return len(block) >= 19 && block[2] == 11 && block[14] == 3 && block[15] == 1 &&
		(string(block[3:14]) == "NETSCAPE2.0" || string(block[3:14]) == "ANIMEXTS1.0")
}

const (
	webpICCFlag   = 0x20
	webpAlphaFlag = 0x10
)

// stripWebP returns the container without metadata or bytes past the declared RIFF
// size, and the size of its single still frame.
func stripWebP(data []byte) ([]byte, int, int, error) {
	if len(data) < 12 || !bytes.Equal(data[:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		return nil, 0, 0, errInvalidImage
	}
	riffEnd := uint64(8) + uint64(binary.LittleEndian.Uint32(data[4:8]))
	if riffEnd > uint64(len(data)) || riffEnd < 12 {
		return nil, 0, 0, errInvalidImage
	}
	data = data[:riffEnd]
	out := make([]byte, 0, len(data))
	out = append(out, data[:12]...)
	canvasWidth, canvasHeight := 0, 0
	frameWidth, frameHeight, frames := 0, 0, 0
	pos := 12
	for pos < len(data) {
		if len(data)-pos < 8 {
			return nil, 0, 0, errInvalidImage
		}
		size := uint64(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payloadEnd := uint64(pos) + 8 + size
		chunkEnd := payloadEnd + size%2
		if chunkEnd > uint64(len(data)) {
			return nil, 0, 0, errInvalidImage
		}
		end := int(chunkEnd)
		kind := string(data[pos : pos+4])
		payload := data[pos+8 : int(payloadEnd)]
		switch kind {
		case "VP8X":
			if len(payload) != 10 || pos != 12 {
				return nil, 0, 0, errInvalidImage
			}
			canvasWidth = int(uint32(payload[4])|uint32(payload[5])<<8|uint32(payload[6])<<16) + 1
			canvasHeight = int(uint32(payload[7])|uint32(payload[8])<<8|uint32(payload[9])<<16) + 1
		case "VP8 ", "VP8L":
			w, h, ok := webpFrameSize(kind, payload)
			if !ok {
				return nil, 0, 0, errInvalidImage
			}
			frameWidth, frameHeight = w, h
			frames++
		}
		switch kind {
		case "VP8X":
			chunkStart := len(out)
			out = append(out, data[pos:end]...)
			// The other flags announce chunks that are dropped.
			out[chunkStart+8] &= webpICCFlag | webpAlphaFlag
		case "VP8 ", "VP8L", "ALPH", "ICCP":
			out = append(out, data[pos:end]...)
		}
		pos = end
	}
	if frames != 1 || canvasWidth != 0 && (canvasWidth != frameWidth || canvasHeight != frameHeight) {
		return nil, 0, 0, errInvalidImage
	}
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	return out, frameWidth, frameHeight, nil
}

func webpFrameSize(kind string, payload []byte) (int, int, bool) {
	switch kind {
	case "VP8 ":
		if len(payload) < 10 || payload[3] != 0x9d || payload[4] != 0x01 || payload[5] != 0x2a {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(payload[6:8]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(payload[8:10]) & 0x3fff)
		return w, h, w > 0 && h > 0
	case "VP8L":
		if len(payload) < 5 || payload[0] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(payload[1:5])
		return int(bits&0x3fff) + 1, int(bits>>14&0x3fff) + 1, true
	}
	return 0, 0, false
}

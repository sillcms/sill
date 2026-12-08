package idempotency

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"io"
	"mime"
	"mime/multipart"
	"slices"
)

func requestBodyHash(body []byte, contentType string) [sha256.Size]byte {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		return sha256.Sum256(body)
	}
	if sum, ok := multipartBodyHash(body, params["boundary"]); ok {
		return sum
	}
	return sha256.Sum256(body)
}

func multipartBodyHash(body []byte, boundary string) ([sha256.Size]byte, bool) {
	var empty [sha256.Size]byte
	outer := sha256.New()
	parts := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			var sum [sha256.Size]byte
			copy(sum[:], outer.Sum(nil))
			return sum, true
		}
		if err != nil {
			return empty, false
		}

		inner := sha256.New()
		keys := make([]string, 0, len(part.Header))
		for key := range part.Header {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			writeHashString(inner, key)
			values := part.Header[key]
			writeHashUint64(inner, uint64(len(values)))
			for _, value := range values {
				writeHashString(inner, value)
			}
		}
		_, copyErr := io.Copy(inner, part)
		closeErr := part.Close()
		if copyErr != nil || closeErr != nil {
			return empty, false
		}
		outer.Write(inner.Sum(nil))
	}
}

func writeHashString(h hash.Hash, value string) {
	writeHashUint64(h, uint64(len(value)))
	h.Write([]byte(value))
}

func writeHashUint64(h hash.Hash, value uint64) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], value)
	h.Write(length[:])
}

package mcpserver

import (
	"bufio"
	"errors"
	"io"
	"net/http"
)

// oneCall refuses a request that holds a list of calls. The SDK accepts lists
// for protocol version 2025-03-26 and keeps every answer in memory until the
// last one is ready. Later versions have no lists.
func oneCall(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := bufio.NewReader(r.Body)
		first, err := firstByte(body)
		if err == nil && first == '[' {
			http.Error(w, "send one call per request, not a list", http.StatusBadRequest)
			return
		}
		if err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, "failed to read body", http.StatusBadRequest)
			return
		}
		r.Body = struct {
			io.Reader
			io.Closer
		}{body, r.Body}
		next.ServeHTTP(w, r)
	})
}

// firstByte skips the white space that JSON allows before a value.
func firstByte(body *bufio.Reader) (byte, error) {
	for {
		b, err := body.ReadByte()
		if err != nil {
			return 0, err
		}
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		}
		return b, body.UnreadByte()
	}
}

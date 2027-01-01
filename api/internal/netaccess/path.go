package netaccess

import (
	"path"
	"strings"
)

// PathKey is the comparable form of a request path: the same lower-case,
// clean path the router's case-insensitive, slash-tolerant matching reaches.
func PathKey(raw string) string {
	return strings.ToLower(path.Clean("/" + raw))
}

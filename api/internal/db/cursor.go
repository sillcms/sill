package db

import (
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Cursor is a place in a list ordered by a time and then by id: the time and id
// of the last row read. In JSON and in a query string it is one opaque text.
type Cursor struct {
	At time.Time
	ID uuid.UUID
}

var errCursor = errors.New("invalid cursor")

// MarshalText implements encoding.TextMarshaler.
func (c Cursor) MarshalText() ([]byte, error) {
	raw := c.At.UTC().Format(time.RFC3339Nano) + "|" + c.ID.String()
	return base64.RawURLEncoding.AppendEncode(nil, []byte(raw)), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (c *Cursor) UnmarshalText(text []byte) error {
	raw, err := base64.RawURLEncoding.DecodeString(string(text))
	if err != nil {
		return errCursor
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return errCursor
	}
	if c.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
		return errCursor
	}
	if c.ID, err = uuid.Parse(id); err != nil {
		return errCursor
	}
	return nil
}

// Args returns the cursor's time and id as query arguments, both NULL for a nil
// cursor, which starts at the first row.
func (c *Cursor) Args() []any {
	if c == nil {
		return []any{nil, nil}
	}
	return []any{c.At, c.ID}
}

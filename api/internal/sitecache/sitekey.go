package sitecache

import (
	"crypto/rand"
	"crypto/subtle"

	"github.com/gofiber/fiber/v3"
)

// SiteKeyHeader carries the site key from the front door to its renderer and
// the API, and from the renderer to the API.
const SiteKeyHeader = "X-Sill-Site-Key"

// NetworkCheckedHeader carries the process-local network key when the front door has already
// applied the network rule to an OAuth request it forwards inside the process.
const NetworkCheckedHeader = "X-Sill-Network-Checked"

// NewSiteKey returns a random key for one process's front door. It is never
// sent to visitors.
func NewSiteKey() string { return rand.Text() }

// FromSite reports whether c carries key in SiteKeyHeader, so it came from
// this site's own front door or from the renderer that door called. An empty
// key matches nothing.
func FromSite(c fiber.Ctx, key string) bool {
	got := c.Get(SiteKeyHeader)
	return key != "" && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(key)) == 1
}

// NetworkChecked reports whether c carries key in NetworkCheckedHeader. An
// empty key matches nothing.
func NetworkChecked(c fiber.Ctx, key string) bool {
	got := c.Get(NetworkCheckedHeader)
	return key != "" && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(key)) == 1
}

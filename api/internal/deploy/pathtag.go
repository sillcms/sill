package deploy

import (
	"net/url"
	"strings"
)

// PathTagPrefix starts the tag the front door files every cached page under,
// so one address can be purged without knowing what the page shows.
const PathTagPrefix = "path:"

// PathTag returns the purge tag for the site address p, a path that starts
// with "/". The path is escaped so the tag is ASCII and holds no comma or
// space, which CDN tag headers use as separators, and a trailing slash is
// dropped so "/about" and "/about/" share one tag.
func PathTag(p string) string {
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
		if p == "" {
			p = "/"
		}
	}
	escaped := (&url.URL{Path: p}).EscapedPath()
	return PathTagPrefix + strings.ReplaceAll(escaped, ",", "%2C")
}

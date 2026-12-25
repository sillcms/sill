// Package cachelifetime is the one table of how long each kind of public
// response stays fresh. The settings store checks saved values against it, and
// the front door takes the lifetime of every response it caches from it.
package cachelifetime

import (
	"fmt"
	"slices"
	"time"
)

// Kind names a kind of public response. Its value is the kind's key in the
// settings API.
type Kind string

const (
	Home      Kind = "home"
	Entries   Kind = "entries"
	Archives  Kind = "archives"
	Search    Kind = "search"
	Feeds     Kind = "feeds"
	Sitemaps  Kind = "sitemaps"
	PublicAPI Kind = "public_api"
	Robots    Kind = "robots"
	Redirects Kind = "redirects"
	// Unpurgeable is a page without the site tag, such as one a custom theme
	// adds without tags. No publish removes it, so it has no setting and stays
	// short.
	Unpurgeable Kind = "unpurgeable"
)

// Max is the longest lifetime a setting may have.
const Max = 24 * time.Hour

// Lifetime says how long a copy is fresh, and for how much longer a CDN may
// show it while it fetches a new one.
type Lifetime struct {
	Fresh, Stale time.Duration
}

// UnpurgedCDN is the longest lifetime sent to a CDN that Sill cannot purge by
// tag: a change shows there only when the copy runs out.
var UnpurgedCDN = Lifetime{Fresh: time.Minute, Stale: 10 * time.Minute}

type row struct {
	kind Kind
	Lifetime
	// page kinds follow PAGE_CACHE_TTL when the server sets it.
	page bool
}

var table = []row{
	{Home, Lifetime{5 * time.Minute, 10 * time.Minute}, true},
	{Entries, Lifetime{time.Hour, 24 * time.Hour}, true},
	{Archives, Lifetime{10 * time.Minute, time.Hour}, true},
	{Search, Lifetime{time.Minute, 5 * time.Minute}, false},
	{Feeds, Lifetime{5 * time.Minute, 10 * time.Minute}, true},
	{Sitemaps, Lifetime{time.Hour, 24 * time.Hour}, true},
	{PublicAPI, Lifetime{time.Minute, 5 * time.Minute}, false},
	{Robots, Lifetime{5 * time.Minute, 10 * time.Minute}, true},
	{Redirects, Lifetime{Fresh: 5 * time.Minute}, false},
	{Unpurgeable, UnpurgedCDN, true},
}

func find(kind Kind) row {
	i := slices.IndexFunc(table, func(r row) bool { return r.kind == kind })
	if i < 0 {
		panic(fmt.Sprintf("cachelifetime: unknown kind %q", kind))
	}
	return table[i]
}

// Seconds holds one lifetime per kind in seconds, as settings store them.
type Seconds map[Kind]int

// Check reports whether a setting may give kind this many seconds.
func Check(kind Kind, seconds int) error {
	if kind == Unpurgeable || !slices.ContainsFunc(table, func(r row) bool { return r.kind == kind }) {
		return fmt.Errorf("unknown kind %q", kind)
	}
	if limit := int(Max / time.Second); seconds < 0 || seconds > limit {
		return fmt.Errorf("must be between 0 and %d seconds", limit)
	}
	return nil
}

// Defaults returns the lifetime each kind with a setting has while none is
// saved. pageTTL is PAGE_CACHE_TTL, or zero when the server does not set it.
func Defaults(pageTTL time.Duration) Seconds {
	out := Seconds{}
	for _, r := range table {
		if r.kind != Unpurgeable {
			out[r.kind] = int(For(r.kind, nil, pageTTL).Fresh / time.Second)
		}
	}
	return out
}

// For returns the lifetime of kind: the saved value, else pageTTL for a page,
// else the table's.
func For(kind Kind, saved Seconds, pageTTL time.Duration) Lifetime {
	r := find(kind)
	if seconds, ok := saved[kind]; ok {
		fresh := min(max(time.Duration(seconds)*time.Second, 0), Max)
		// A shorter lifetime asks for newer pages, so a CDN may show an old
		// copy for less time too.
		stale := time.Duration(float64(r.Stale) * min(float64(fresh)/float64(r.Fresh), 1))
		return Lifetime{Fresh: fresh, Stale: stale}
	}
	if r.page && pageTTL > 0 {
		return Lifetime{Fresh: pageTTL, Stale: UnpurgedCDN.Stale}
	}
	return r.Lifetime
}

// ForUnpurgedCDN shortens l for a CDN that Sill cannot purge by tag. A longer
// PAGE_CACHE_TTL raises the limit: its operator chose how long a CDN keeps a page.
func (l Lifetime) ForUnpurgedCDN(pageTTL time.Duration) Lifetime {
	return Lifetime{
		Fresh: min(l.Fresh, max(UnpurgedCDN.Fresh, pageTTL)),
		Stale: min(l.Stale, UnpurgedCDN.Stale),
	}
}

package cachelifetime

import (
	"maps"
	"testing"
	"time"
)

func TestForPrefersTheSavedValueThenPageTTL(t *testing.T) {
	saved := Seconds{Entries: 600, Home: 0, Feeds: 86400}
	tests := []struct {
		name    string
		kind    Kind
		saved   Seconds
		pageTTL time.Duration
		want    Lifetime
	}{
		{"default", Entries, nil, 0, Lifetime{time.Hour, 10 * time.Minute}},
		{"saved, with a shorter stale time in step", Entries, saved, 0, Lifetime{10 * time.Minute, 100 * time.Second}},
		{"saved wins over PAGE_CACHE_TTL", Entries, saved, time.Minute, Lifetime{10 * time.Minute, 100 * time.Second}},
		{"saved zero", Home, saved, time.Minute, Lifetime{}},
		{"saved longer than the default keeps the stale time", Feeds, saved, 0, Lifetime{24 * time.Hour, 10 * time.Minute}},
		{"PAGE_CACHE_TTL for a page", Archives, saved, 90 * time.Second, Lifetime{90 * time.Second, 10 * time.Minute}},
		{"PAGE_CACHE_TTL above the limit of a setting", Sitemaps, nil, 48 * time.Hour, Lifetime{48 * time.Hour, 10 * time.Minute}},
		{"PAGE_CACHE_TTL leaves the public API alone", PublicAPI, nil, time.Hour, Lifetime{time.Minute, 5 * time.Minute}},
		{"PAGE_CACHE_TTL leaves redirects alone", Redirects, nil, time.Hour, Lifetime{Fresh: 5 * time.Minute}},
		{"stored value out of range", Entries, Seconds{Entries: 10_000_000}, 0, Lifetime{24 * time.Hour, 10 * time.Minute}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := For(test.kind, test.saved, test.pageTTL); got != test.want {
				t.Fatalf("For = %v, want %v", got, test.want)
			}
		})
	}
}

func TestNoKindIsShownStaleForLongerThanTenMinutes(t *testing.T) {
	for _, r := range table {
		for _, saved := range []Seconds{nil, {r.kind: 86400}} {
			if got := For(r.kind, saved, 0).Stale; got > 10*time.Minute {
				t.Errorf("%s with %v saved: stale for %s, want 10m at most", r.kind, saved, got)
			}
		}
	}
}

func TestDecodeLeavesOutWhatItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		stored  string
		want    Seconds
		wantErr bool
	}{
		{`{}`, Seconds{}, false},
		{`{"entries": 7200, "feeds": 0}`, Seconds{Entries: 7200, Feeds: 0}, false},
		{`{"entries": null, "feeds": 0}`, Seconds{Feeds: 0}, false},
		{`{"entries": "1h", "feeds": 60}`, Seconds{Feeds: 60}, true},
		{`{"entries": 1.5, "feeds": 60}`, Seconds{Feeds: 60}, true},
		{`{"entries": 99999999999999999999, "feeds": 60}`, Seconds{Feeds: 60}, true},
		{`[]`, Seconds{}, true},
	} {
		got, err := Decode([]byte(tc.stored))
		if !maps.Equal(got, tc.want) || got == nil || (err != nil) != tc.wantErr {
			t.Errorf("Decode(%s) = %v, %v, want %v and an error: %v", tc.stored, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestForUnpurgedCDN(t *testing.T) {
	tests := []struct {
		name    string
		in      Lifetime
		pageTTL time.Duration
		want    Lifetime
	}{
		{"long", Lifetime{time.Hour, 24 * time.Hour}, 0, Lifetime{time.Minute, 10 * time.Minute}},
		{"already short", Lifetime{10 * time.Second, 20 * time.Second}, 0, Lifetime{10 * time.Second, 20 * time.Second}},
		{"a longer PAGE_CACHE_TTL is the operator's choice", Lifetime{time.Hour, 24 * time.Hour}, 30 * time.Minute, Lifetime{30 * time.Minute, 10 * time.Minute}},
		{"a shorter PAGE_CACHE_TTL does not lower a saved value further", Lifetime{time.Hour, 0}, 5 * time.Second, Lifetime{Fresh: time.Minute}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.in.ForUnpurgedCDN(test.pageTTL); got != test.want {
				t.Fatalf("ForUnpurgedCDN = %v, want %v", got, test.want)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	for kind, seconds := range map[Kind]int{Home: 0, Entries: 86400} {
		if err := Check(kind, seconds); err != nil {
			t.Errorf("Check(%s, %d) = %v, want nil", kind, seconds, err)
		}
	}
	for kind, seconds := range map[Kind]int{Home: -1, Entries: 86401, Unpurgeable: 60, "posts": 60} {
		if err := Check(kind, seconds); err == nil {
			t.Errorf("Check(%s, %d) = nil, want an error", kind, seconds)
		}
	}
}

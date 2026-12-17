// Copyright 2026 Zen Labs Corporation
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// The permalink inference and pattern helpers in this file are ported from
// Hatamoto's backend/internal/wpimport/permalink.go at commit 6669992.

package importer

import (
	"net/url"
	"strings"
	"time"
)

// InferPermalink derives the WordPress permalink structure
// ("/%year%/%monthnum%/%postname%/") from the link of one post, its slug, date
// and id. It returns "" when the link does not end in the slug (plain
// "?p=123" permalinks, or a post whose slug was changed after the link).
func InferPermalink(link, slug, id string, date time.Time) string {
	if slug == "" {
		return ""
	}
	sourcePath := pathOf(link)
	// A decoded %00 would reach the jsonb import report as \u0000, which
	// PostgreSQL rejects, failing the whole scan.
	if strings.ContainsRune(sourcePath, 0) {
		return ""
	}
	segs := splitPath(sourcePath)
	if len(segs) == 0 || segs[len(segs)-1] != slug {
		return ""
	}
	out := make([]string, len(segs))
	prev := ""
	for i, s := range segs {
		tok := s // anything else (a fixed prefix like "blog") stays literal
		switch {
		case i == len(segs)-1:
			tok = "%postname%"
		case s == date.Format("2006") && len(s) == 4:
			tok = "%year%"
		case s == date.Format("01") && prev == "%year%":
			tok = "%monthnum%"
		case s == date.Format("02") && prev == "%monthnum%":
			tok = "%day%"
		case s == id && id != "":
			tok = "%post_id%"
		}
		out[i], prev = tok, tok
	}
	res := "/" + strings.Join(out, "/")
	if strings.HasSuffix(sourcePath, "/") {
		res += "/"
	}
	return res
}

func splitPath(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// PatternFromPermalink converts a WordPress structure to a URL pattern
// ("/{year}/{month}/{slug}"). ok is false when the structure uses something a
// pattern cannot express (post ids, categories, authors), or when it has no
// post-name segment.
func PatternFromPermalink(structure string) (pattern string, ok bool) {
	if structure == "" {
		return "", false
	}
	tokens := map[string]string{
		"%year%": "{year}", "%monthnum%": "{month}", "%day%": "{day}", "%postname%": "{slug}",
	}
	var out []string
	hasSlug := false
	for _, seg := range splitPath(structure) {
		if t, known := tokens[seg]; known {
			if t == "{slug}" {
				hasSlug = true
			}
			out = append(out, t)
			continue
		}
		if strings.Contains(seg, "%") {
			return "", false
		}
		out = append(out, seg)
	}
	if !hasSlug {
		return "", false
	}
	return "/" + strings.Join(out, "/"), true
}

// pathOf returns the URL path of a link ("" for an unparsable one), without
// query string and fragment.
func pathOf(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	return u.Path
}

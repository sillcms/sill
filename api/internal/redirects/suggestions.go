package redirects

import (
	"context"
	"sort"
	"strings"
	"time"
)

// Suggestion is one not-found path with public URLs that may answer it.
type Suggestion struct {
	Path             string    `json:"path"`
	Hits             int64     `json:"hits"`
	FirstSeen        time.Time `json:"first_seen"`
	LastSeen         time.Time `json:"last_seen"`
	SuggestedTargets []string  `json:"suggested_targets"`
}

const suggestionCandidateLimit = 200

// Suggestions returns the most-hit not-found paths with up to three published
// entry URLs whose slugs are nearest to each path's final segment.
func (s *Store) Suggestions(ctx context.Context, limit int) ([]Suggestion, error) {
	rows, err := s.pool.Query(ctx, `SELECT path, hits, first_seen, last_seen
		FROM not_found_log ORDER BY hits DESC, last_seen DESC, path LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	out := []Suggestion{}
	for rows.Next() {
		suggestion := Suggestion{SuggestedTargets: []string{}}
		if err := rows.Scan(&suggestion.Path, &suggestion.Hits, &suggestion.FirstSeen, &suggestion.LastSeen); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, suggestion)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(out) == 0 {
		return out, nil
	}

	langs, err := ActiveLanguages(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	type missing struct {
		lang string
		slug string
	}
	misses := make([]missing, len(out))
	needed := map[string]bool{}
	for i, suggestion := range out {
		lang, rest := languageForPath(suggestion.Path, langs)
		slug := finalPathSegment(rest)
		misses[i] = missing{lang: lang.Code, slug: slug}
		if slug != "" && lang.Code != "" {
			needed[lang.Code] = true
		}
	}
	codes := make([]string, 0, len(needed))
	for code := range needed {
		codes = append(codes, code)
	}
	candidates := map[string][]EntryRef{}
	if len(codes) > 0 {
		candidates, err = s.publishedSuggestionCandidates(ctx, codes)
		if err != nil {
			return nil, err
		}
	}
	for i := range out {
		if misses[i].slug == "" {
			continue
		}
		out[i].SuggestedTargets = rankSuggestedTargets(misses[i].slug, candidates[misses[i].lang], langs)
	}
	return out, nil
}

// publishedSuggestionCandidates bounds each language to its newest published
// entries so a large archive cannot make this admin lookup unbounded.
func (s *Store) publishedSuggestionCandidates(ctx context.Context, codes []string) (map[string][]EntryRef, error) {
	rows, err := s.pool.Query(ctx, `WITH ranked AS (
		SELECT type, slug, lang,
			row_number() OVER (PARTITION BY lang ORDER BY published_at DESC NULLS LAST, id) AS candidate_rank
		FROM entries
		WHERE status = 'published' AND lang = ANY($1::text[])
	)
	SELECT type, slug, lang FROM ranked WHERE candidate_rank <= $2`, codes, suggestionCandidateLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]EntryRef{}
	for rows.Next() {
		var candidate EntryRef
		if err := rows.Scan(&candidate.Type, &candidate.Slug, &candidate.Lang); err != nil {
			return nil, err
		}
		out[candidate.Lang] = append(out[candidate.Lang], candidate)
	}
	return out, rows.Err()
}

func languageForPath(path string, langs []Language) (Language, string) {
	var fallback Language
	for _, lang := range langs {
		if lang.IsDefault {
			fallback = lang
		}
		if lang.URLPrefix == "" {
			continue
		}
		prefix := "/" + strings.Trim(lang.URLPrefix, "/")
		if path == prefix {
			return lang, "/"
		}
		if strings.HasPrefix(path, prefix+"/") {
			return lang, path[len(prefix):]
		}
	}
	if fallback.Code == "" && len(langs) > 0 {
		fallback = langs[0]
	}
	return fallback, path
}

func finalPathSegment(path string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	path = strings.TrimRight(path, "/")
	if path == "" {
		return ""
	}
	return strings.ToLower(path[strings.LastIndexByte(path, '/')+1:])
}

type scoredTarget struct {
	target   string
	distance int
}

func rankSuggestedTargets(slug string, candidates []EntryRef, langs []Language) []string {
	scored := make([]scoredTarget, 0, len(candidates))
	for _, candidate := range candidates {
		if EntryPathReserved(candidate, langs) {
			continue
		}
		scored = append(scored, scoredTarget{
			target:   EntryPath(candidate, langs),
			distance: editDistance(slug, strings.ToLower(candidate.Slug)),
		})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].distance == scored[j].distance {
			return scored[i].target < scored[j].target
		}
		return scored[i].distance < scored[j].distance
	})
	out := []string{}
	seen := map[string]bool{}
	for _, candidate := range scored {
		if seen[candidate.target] {
			continue
		}
		seen[candidate.target] = true
		out = append(out, candidate.target)
		if len(out) == 3 {
			break
		}
	}
	return out
}

func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	previous := make([]int, len(br)+1)
	for j := range previous {
		previous[j] = j
	}
	for i, ra := range ar {
		current := make([]int, len(br)+1)
		current[0] = i + 1
		for j, rb := range br {
			cost := 0
			if ra != rb {
				cost = 1
			}
			current[j+1] = min(previous[j+1]+1, current[j]+1, previous[j]+cost)
		}
		previous = current
	}
	return previous[len(br)]
}

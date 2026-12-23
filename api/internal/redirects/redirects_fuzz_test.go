package redirects

import (
	"bytes"
	"net/url"
	"strings"
	"testing"
	"unicode"
)

func FuzzRedirectCSVValidation(f *testing.F) {
	for _, seed := range []string{
		"source_path,target,status\n/old/,/new/,301\n",
		"/old/,https://example.test/new/,302\n",
		"/blog/:slug/,https://example.test/:slug/,301\n",
		"/files/*,https://example.test/files/:splat,307\n",
		"//evil/,javascript:alert(1),301\n",
		"not-a-path,not-a-target,999\n",
		"\"bad,csv\n",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		rows, err := ParseCSV(bytes.NewReader(data))
		if err != nil {
			return
		}
		if len(rows) > MaxImportRows {
			t.Fatalf("ParseCSV returned %d rows, cap %d", len(rows), MaxImportRows)
		}
		for i, in := range rows {
			if err := in.validate(); err != nil {
				continue
			}
			if !fuzzRedirectSitePath(in.SourcePath) {
				t.Fatalf("row %d accepted unsafe source path %q", i, in.SourcePath)
			}
			p, ok := parseSource(in.SourcePath)
			if !ok {
				t.Fatalf("row %d accepted unparseable source path %q", i, in.SourcePath)
			}
			if tokensOutsidePath(in.Target, p.params) {
				t.Fatalf("row %d accepted parameter outside target path: source %q target %q", i, in.SourcePath, in.Target)
			}
			placeholders := map[string]string{}
			for _, name := range p.params {
				placeholders[name] = name
			}
			expanded, ok := expandTarget(in.Target, placeholders)
			if !ok || !fuzzRedirectSafeTarget(expanded) {
				t.Fatalf("row %d accepted unsafe target %q (expanded %q)", i, in.Target, expanded)
			}
			for _, name := range p.params {
				for _, hostile := range []string{"..", "//evil.example", `\evil`, "a b", "\x00"} {
					values := map[string]string{}
					for param := range placeholders {
						values[param] = "safe"
					}
					values[name] = hostile
					expanded, ok := expandTarget(in.Target, values)
					if ok && !fuzzRedirectSafeTarget(expanded) {
						t.Fatalf("row %d target %q expands to unsafe %q with %s=%q", i, in.Target, expanded, name, hostile)
					}
				}
			}
		}
	})
}

func fuzzRedirectSitePath(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.HasPrefix(path, `/\`) &&
		!strings.ContainsFunc(path, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}

func fuzzRedirectSafeTarget(target string) bool {
	if strings.ContainsFunc(target, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return false
	}
	if strings.HasPrefix(target, "/") {
		return !strings.HasPrefix(target, "//") && !strings.HasPrefix(target, `/\`)
	}
	u, err := url.Parse(target)
	return err == nil && u.Host != "" && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https"))
}

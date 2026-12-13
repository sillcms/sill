package deploy

import "testing"

func progressOf(lines ...string) *buildProgress {
	p := &buildProgress{}
	for _, line := range lines {
		_, _ = p.Write([]byte(line))
	}
	p.finish()
	return p
}

const routesBanner = "\n generating static routes \n"

func TestBuildProgressTakesThePageOnlyFromAstrosRouteLog(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"route log", []string{routesBanner, "12:00:00   ├─ /a/index.html"}, "/a/index.html"},
		{"prerendering", []string{"\n prerendering static routes \n", "12:00:00   ├─ /a/index.html"}, "/a/index.html"},
		{"numbered listing", []string{routesBanner, "3.  ├─ /srv/app/x.html"}, ""},
		{"short clock", []string{routesBanner, "12   ├─ /srv/app/x.html"}, ""},
		{"missing seconds", []string{routesBanner, "17:04   ├─ /home/site/web/index.html"}, ""},
		{"one-digit minute", []string{routesBanner, "17:4:05   ├─ /home/site/web/index.html"}, ""},
		{"dotted clock", []string{routesBanner, "17.04.05   ├─ /home/site/web/index.html"}, ""},
		{"non-ascii digits", []string{routesBanner, "١٢:٠٠:٠٠   ├─ /home/site/web/index.html"}, ""},
		{"impossible clock", []string{routesBanner, "99:99:99   ├─ /srv/app/x.html"}, ""},
		{"wrong spacing", []string{routesBanner, "12:00:00 ├─ /srv/app/x.html"}, ""},
		{"before the routes", []string{"12:00:00   ├─ /home/site/web/index.html"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := progressOf(tc.lines...).failedPage(); got != tc.want {
				t.Fatalf("failedPage = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildProgressCountsOnlyAstrosCompletions(t *testing.T) {
	for _, tc := range []struct {
		tail string
		done int
		page string
	}{
		{" (+12ms) ", 1, ""},
		{" (+1.23s) ", 1, ""},
		{" (+1m 5s) ", 1, ""},
		{" (+3ms) (file not created, response body was empty)", 0, ""},
		{" (cached)", 1, ""},
		{" (restored)", 1, ""},
		{"(+not-a-completion)", 0, "/a/index.html"},
		{"(+12ms", 0, "/a/index.html"},
		{"(+12ms) trailing", 0, "/a/index.html"},
		{"(cached) trailing", 0, "/a/index.html"},
	} {
		t.Run(tc.tail, func(t *testing.T) {
			p := progressOf(routesBanner, "12:00:00   ├─ /a/index.html", "12:00:01 [WARN] [theme] unknown block \"hero\"\n", tc.tail+"\n")
			if p.done != tc.done {
				t.Fatalf("done = %d, want %d", p.done, tc.done)
			}
			if got := p.failedPage(); got != tc.page {
				t.Fatalf("failedPage = %q, want %q", got, tc.page)
			}
		})
	}
}

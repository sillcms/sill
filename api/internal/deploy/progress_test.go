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

func TestBuildProgressCountsOnlyAstrosCompletions(t *testing.T) {
	for _, tc := range []struct {
		tail string
		done int
	}{
		{" (+12ms) ", 1},
		{" (+1.23s) ", 1},
		{" (+1m 5s) ", 1},
		{" (+3ms) (file not created, response body was empty)", 0},
		{" (cached)", 1},
		{" (restored)", 1},
		{"(+not-a-completion)", 0},
		{"(+12ms", 0},
		{"(+12ms) trailing", 0},
		{"(cached) trailing", 0},
	} {
		t.Run(tc.tail, func(t *testing.T) {
			p := progressOf("12:00:00   ├─ /a/index.html", "12:00:01 [WARN] [theme] unknown block \"hero\"\n", tc.tail+"\n")
			if p.done != tc.done {
				t.Fatalf("done = %d, want %d", p.done, tc.done)
			}
		})
	}
}

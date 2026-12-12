package deploy

import (
	"errors"
	"testing"
	"time"
)

func TestNewBuildError(t *testing.T) {
	env := []string{"HOME=/home/builder", "CMS_API_URL=http://cms-api.internal:8795", "NODE_ENV=production", "LANG=en"}
	tests := []struct {
		name       string
		output     string
		timedOut   bool
		wantPage   string
		wantDone   int
		wantReason string
	}{
		{
			name: "astro render error",
			output: "\x1b[32m12:00:00\x1b[39m ▶ src/pages/[...slug].astro\n" +
				"12:00:00   ├─ /a/index.html (+2ms)\n" +
				"12:00:00   ├─ /b/index.html\n" +
				"12:00:01 [ERROR] [build] Cannot read 'title' in /home/builder/web/src/pages/x.astro from http://cms-api.internal:8795\n" +
				"  Stack trace:\n    at /home/builder/web/node_modules/astro/dist/x.js:1:1\n",
			wantPage:   "/b/index.html",
			wantDone:   1,
			wantReason: "Cannot read 'title' in [path] from [redacted]",
		},
		{
			name:       "message on the line after the marker",
			output:     "▶ src/pages/index.astro\n[ERROR]\n\n  Missing parameter: slug\n",
			wantPage:   "src/pages/index.astro",
			wantReason: "Missing parameter: slug",
		},
		{
			name:       "no error line",
			output:     "installing...\n",
			wantReason: "The build command failed.",
		},
		{
			name:       "timeout",
			output:     "12:00:00   ├─ /a/index.html (+2ms)\n",
			timedOut:   true,
			wantPage:   "/a/index.html",
			wantDone:   1,
			wantReason: "The build timed out after 10m0s.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			be := newBuildError(errors.New("static build failed"), tc.output, tc.timedOut, 10*time.Minute, envSecrets(env))
			if be.Page != tc.wantPage || be.PagesDone != tc.wantDone || be.Reason != tc.wantReason {
				t.Fatalf("got page %q done %d reason %q, want %q %d %q", be.Page, be.PagesDone, be.Reason, tc.wantPage, tc.wantDone, tc.wantReason)
			}
		})
	}
}

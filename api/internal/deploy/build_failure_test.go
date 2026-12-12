package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestNewBuildError(t *testing.T) {
	env := []string{"HOME=/home/builder", "CMS_API_URL=http://cms-api.internal:8795", "NODE_ENV=production", "LANG=en", "TOKEN=ab12", "SECRET=s3cr3t-value"}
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
			wantReason: "Cannot read 'title' in [path] from [path]",
		},
		{
			name:       "message on the line after the marker",
			output:     "▶ src/pages/index.astro\n[ERROR]\n\n  Missing parameter: slug\n",
			wantPage:   "src/pages/index.astro",
			wantReason: "Missing parameter: slug",
		},
		{
			name:       "bare file name",
			output:     "[ERROR] Could not parse secrets.env or Layout.astro:12\n",
			wantReason: "Could not parse [file] or [file]:12",
		},
		{
			name:       "relative paths",
			output:     "[ERROR] Cannot find src/x in web/src/pages/deep/x.astro\n",
			wantReason: "Cannot find [path] in [path]",
		},
		{
			name:       "short environment value",
			output:     "[ERROR] token ab12 rejected for en\n",
			wantReason: "token [redacted] rejected for [redacted]",
		},
		{
			name:       "long environment value",
			output:     "[ERROR] auth failed with s3cr3t-value\n",
			wantReason: "auth failed with [redacted]",
		},
		{
			name:       "host of a URL value",
			output:     "[ERROR] connect ECONNREFUSED cms-api.internal:8795; getaddrinfo ENOTFOUND cms-api.internal\n",
			wantReason: "connect ECONNREFUSED [redacted]; getaddrinfo ENOTFOUND [redacted]",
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
			progress := &buildProgress{}
			_, _ = progress.Write([]byte(tc.output))
			be := newBuildError(errors.New("static build failed"), tc.output, progress, tc.timedOut, 10*time.Minute, envSecrets(env))
			if be.Page != tc.wantPage || be.PagesDone != tc.wantDone || be.Reason != tc.wantReason {
				t.Fatalf("got page %q done %d reason %q, want %q %d %q", be.Page, be.PagesDone, be.Reason, tc.wantPage, tc.wantDone, tc.wantReason)
			}
		})
	}
}

// A long build's page lines scroll out of the 64 KiB tail the error keeps;
// the count must still cover every page.
func TestBuildProgressCountsPastTheTail(t *testing.T) {
	tail := &staticTailBuffer{limit: 64 << 10}
	progress := &buildProgress{}
	var out strings.Builder
	const pages = 3000
	for i := range pages {
		fmt.Fprintf(&out, "12:00:00   ├─ /posts/page-%04d/index.html (+2ms)\n", i)
	}
	out.WriteString("[ERROR] boom")
	data := []byte(out.String())
	// Odd chunk sizes split lines across writes.
	for len(data) > 0 {
		n := min(len(data), 777)
		_, _ = tail.Write(data[:n])
		_, _ = progress.Write(data[:n])
		data = data[n:]
	}
	be := newBuildError(errors.New("static build failed"), tail.String(), progress, false, time.Minute, nil)
	if be.PagesDone != pages || be.Page != fmt.Sprintf("/posts/page-%04d/index.html", pages-1) {
		t.Fatalf("got done %d page %q, want %d", be.PagesDone, be.Page, pages)
	}
	if strings.Count(tail.String(), "├─") >= pages {
		t.Fatal("the tail kept every page line; the test needs more output")
	}
}

func TestFailureReasonNonBuild(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"database error", errors.New(`ERROR: relation "secret_table" does not exist (SQLSTATE 42P01)`), "The run failed; the server log has the details."},
		{"deploy hook", stepFailure(&WebhookPublisher{}, errors.New("deploy hook: dial tcp 10.0.0.5:443: refused")), "The deploy hook failed; the server log has the details."},
		{"static setup", stepFailure(&StaticPublisher{}, errors.New("static build lock: pq: password=hunter2")), "The static build could not run; the server log has the details."},
		{"other step", stepFailure(PublisherFunc(nil), errors.New("cdn purge returned 403 for https://api.example/zone/abc")), "A publish step failed; the server log has the details."},
		{"timeout", fmt.Errorf("purge: %w", context.DeadlineExceeded), "The run timed out."},
		{"build error inside a step", stepFailure(&StaticPublisher{}, &BuildError{Reason: "Missing parameter: slug", err: errors.New("x")}), "Missing parameter: slug"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := failureReason(tc.err); got != tc.want {
				t.Fatalf("failureReason = %q, want %q", got, tc.want)
			}
		})
	}
}

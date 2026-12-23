package deploy

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestFailedPageRejectsAReportPastTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), buildReportName)
	report := []byte(`{"page":"/broken/"}`)
	report = append(report, bytes.Repeat([]byte(" "), maxBuildReport-len(report))...)
	report = append(report, '{')
	if err := os.WriteFile(path, report, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := failedPage(path); got != "" {
		t.Fatalf("failedPage of an oversized report = %q, want empty", got)
	}
}

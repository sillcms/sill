package deploy

import (
	"encoding/json"
	"io"
	"os"
)

// buildReportName is the file in the static output directory in which the build
// names the page it is rendering. It is outside builds/, so it is never served.
const buildReportName = "build-report.json"

const maxBuildReport = 16 << 10

// failedPage returns the page the build report at path names, or "" when the
// report is missing, unreadable or names nothing safe to show.
func failedPage(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBuildReport+1))
	if err != nil || len(data) > maxBuildReport {
		return ""
	}
	var report struct {
		Page string `json:"page"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return ""
	}
	return safePagePath(report.Page)
}

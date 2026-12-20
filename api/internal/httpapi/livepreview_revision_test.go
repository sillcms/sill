package httpapi

import "testing"

func TestLivePreviewRevisionFallsBackToZero(t *testing.T) {
	for header, want := range map[string]int64{
		"":                      0,
		"abc":                   0,
		"99999999999999999999":  0, // out of range: ParseInt saturates and errors
		"-99999999999999999999": 0,
		"42":                    42,
	} {
		if got := livePreviewRevision(header); got != want {
			t.Errorf("livePreviewRevision(%q) = %d, want %d", header, got, want)
		}
	}
}

package one

import (
	"strings"
	"testing"
)

func TestPrepareEnvironmentRequiresSiteAndAdminURLsWithAnExample(t *testing.T) {
	_, err := PrepareEnvironment([]string{}, t.TempDir())
	if err == nil {
		t.Fatal("PrepareEnvironment accepted missing SITE_URL and ADMIN_URL")
	}
	for _, want := range []string{"SITE_URL", "ADMIN_URL", "https://www.example.com", "https://admin.example.com"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
}

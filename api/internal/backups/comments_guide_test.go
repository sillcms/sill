package backups

import (
	"os"
	"strings"
	"testing"
)

func TestBackupGuideRepeatsCommentDeletionsAfterRestore(t *testing.T) {
	guide, err := os.ReadFile("../../../docs/guides/backups.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(guide)
	for _, want := range []string{
		"comments were deleted by email",
		"restore brings them back",
		"POST /api/v1/admin/comments/delete-by-email",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("backup guide lacks %q", want)
		}
	}
}

package terms

import (
	"errors"
	"testing"

	"gocms/api/internal/db"
)

func TestGroupConflictIsAConflict(t *testing.T) {
	if !errors.Is(errGroupConflict, ErrConflict) {
		t.Error("errGroupConflict does not match terms.ErrConflict")
	}
	if !errors.Is(errGroupConflict, db.ErrConflict) {
		t.Error("errGroupConflict does not match db.ErrConflict, so the API would answer 500")
	}
	if got := errGroupConflict.Error(); got != "the translation group already has a term in this language" {
		t.Errorf("message = %q", got)
	}
}

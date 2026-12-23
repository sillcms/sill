package types

import (
	"testing"

	"gocms/api/internal/model"
)

func TestDeclaredTypesAreValid(t *testing.T) {
	if _, err := model.New(All()...); err != nil {
		t.Fatal(err)
	}
}

package types

import "testing"

func TestDeclaredTypesAreValid(t *testing.T) {
	if _, err := Model(); err != nil {
		t.Fatal(err)
	}
}

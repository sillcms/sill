package types

import (
	"bytes"
	"os"
	"testing"

	"gocms/api/internal/model"
)

// TestModelMatchesItsLock stops a model change whose lock is not in the same
// commit, so every change shows in the diff of model.lock.json.
func TestModelMatchesItsLock(t *testing.T) {
	raw, err := os.ReadFile("../model.lock.json")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := model.ParseLock(raw)
	if err != nil {
		t.Fatal(err)
	}
	m, err := model.New(All()...)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range m.Breaks(lock) {
		t.Errorf("this change can hurt stored entries: %s", line)
	}
	current, err := m.LockJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, current) {
		t.Error("model.lock.json does not match the declared types: run `go run ./cmd/sill model check` in api, then `go run ./cmd/sill model lock`, and commit the lock")
	}
	accessors, err := os.ReadFile("../../../../web/src/lib/declared-fields.ts")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(accessors, m.FieldAccessors()) {
		t.Error("web/src/lib/declared-fields.ts does not match the declared types: run `go run ./cmd/sill model lock` in api and commit it")
	}
}

package storage

import (
	"bytes"
	"context"
	"testing"
)

func TestLocalRejectsTraversal(t *testing.T) {
	d, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"../escape", "a/../../escape", "/absolute"} {
		if err := d.Put(context.Background(), key, bytes.NewReader(nil), 0, "text/plain"); err == nil {
			t.Fatalf("Put(%q) succeeded", key)
		}
	}
}

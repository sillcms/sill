package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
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

func TestSniffKnowsAVIF(t *testing.T) {
	if got := Sniff([]byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00")); got != "image/avif" {
		t.Fatalf("Sniff = %q", got)
	}
	if got := Sniff([]byte("<html>")); got == "image/avif" {
		t.Fatalf("Sniff = %q", got)
	}
}

func TestLocalPutNewKeepsAnExistingObject(t *testing.T) {
	d, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(body string) error {
		return d.PutNew(t.Context(), "2026/12/file.txt", strings.NewReader(body), int64(len(body)), "text/plain")
	}
	if err := put("first"); err != nil {
		t.Fatal(err)
	}
	if err := put("second"); !errors.Is(err, ErrExists) {
		t.Errorf("second PutNew = %v, want ErrExists", err)
	}
	r, err := d.Open(t.Context(), "2026/12/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if got, err := io.ReadAll(r); err != nil || string(got) != "first" {
		t.Errorf("object = %q, %v, want the first one", got, err)
	}
}

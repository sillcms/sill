package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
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

func TestLocalListsWholeObjectsInKeyOrder(t *testing.T) {
	d, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := d.List(t.Context(), "pending/", "", 10); err != nil || len(got) != 0 {
		t.Errorf("List of a missing directory = %v, %v; want nothing", got, err)
	}
	// "." sorts before "/", so a directory comes after a file that extends its name.
	for _, key := range []string{"pending/a/1.png", "pending/a.png", "pending/b.png", "pending/.upload-1", "2026/12/c.png"} {
		if err := d.Put(t.Context(), key, strings.NewReader("four"), 4, "image/png"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		after string
		max   int
		want  []string
	}{
		{"", 10, []string{"pending/a.png", "pending/a/1.png", "pending/b.png"}},
		{"", 2, []string{"pending/a.png", "pending/a/1.png"}},
		{"pending/a/1.png", 2, []string{"pending/b.png"}},
	} {
		got, err := d.List(t.Context(), "pending/", tc.after, tc.max)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, object := range got {
			keys = append(keys, object.Key)
			if object.Size != 4 || object.LastModified.IsZero() {
				t.Errorf("List gave %+v, want its size and time", object)
			}
		}
		if !slices.Equal(keys, tc.want) {
			t.Errorf("List(after %q, max %d) = %v, want %v", tc.after, tc.max, keys, tc.want)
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

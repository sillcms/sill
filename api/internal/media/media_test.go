package media

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestCreateRejectsSpoofedAndUnsafeTypes(t *testing.T) {
	store := &Store{}
	for _, tc := range []struct {
		name     string
		filename string
		body     []byte
	}{
		{"html named png", "attack.png", []byte("<!doctype html><script>alert(1)</script>")},
		{"svg", "image.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := store.Create(context.Background(), tc.filename, "", "", nil, bytes.NewReader(tc.body), 1024, nil)
			var validation ValidationError
			if !errors.As(err, &validation) || validation.Msg != "unsupported file type" {
				t.Fatalf("Create error = %v", err)
			}
		})
	}
}

func TestCreateRejectsOversize(t *testing.T) {
	store := &Store{}
	_, err := store.Create(context.Background(), "large.png", "", "", nil, bytes.NewReader(make([]byte, 11)), 10, nil)
	var validation ValidationError
	if !errors.As(err, &validation) || validation.Msg != "file is too large" {
		t.Fatalf("Create error = %v", err)
	}
}

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunWarnsAndDelegatesToSill(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"entries", "list", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(entries list --help) code = %d, want 0", code)
	}
	if !strings.Contains(stderr.String(), "now called sill") {
		t.Errorf("stderr = %q, want rename notice", stderr.String())
	}
	if !strings.Contains(stderr.String(), "usage: sill entries list") {
		t.Errorf("stderr = %q, want sill command usage", stderr.String())
	}
}

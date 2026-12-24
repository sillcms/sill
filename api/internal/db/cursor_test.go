package db

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCursorSurvivesJSONToTheMicrosecond(t *testing.T) {
	want := Cursor{At: time.Date(2026, 12, 24, 10, 0, 0, 123456000, time.UTC), ID: uuid.New()}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got Cursor
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !got.At.Equal(want.At) || got.ID != want.ID {
		t.Fatalf("got %+v from %s, want %+v", got, raw, want)
	}
}

func TestCursorRefusesOtherText(t *testing.T) {
	for _, raw := range []string{"%", "bm90IGEgY3Vyc29y", "MjAyNi0xMi0yNHx4", "eHw2YmE3YjgxMC05ZGFkLTExZDEtODBiNC0wMGMwNGZkNDMwYzg"} {
		if err := new(Cursor).UnmarshalText([]byte(raw)); err == nil {
			t.Errorf("UnmarshalText(%q) took it for a cursor", raw)
		}
	}
}

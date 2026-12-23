package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"gocms/api/internal/model"
)

func TestServerRefusesToStartWithAWrongContentModel(t *testing.T) {
	prevExit, prevLog := exit, slog.Default()
	t.Cleanup(func() { exit = prevExit; slog.SetDefault(prevLog) })
	var log bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	code := 0
	exit = func(status int) { code = status }

	mustContentModel([]model.Type{{
		Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar",
		ListColumns: []string{"title"},
		Fields:      []model.Field{model.Text("slug")},
	}})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	for _, want := range []string{"event", "slug", "the key is reserved"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log = %s, want it to contain %q", log.String(), want)
		}
	}
}

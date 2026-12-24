package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

func eventModel(t *testing.T, fields ...model.Field) *model.Model {
	t.Helper()
	m, err := model.New(model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar",
		ListColumns: []string{"title"}, Fields: fields})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestModelLockAndCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock.json")
	var stdout, stderr bytes.Buffer
	if err := writeLock(eventModel(t, model.Text("venue")), path, &stdout); err != nil {
		t.Fatal(err)
	}

	added := eventModel(t, model.Text("venue"), model.Text("memo"))
	stdout.Reset()
	if err := checkLock(added, path, &stdout, &stderr); err != nil || !strings.Contains(stdout.String(), "out of date") || !strings.Contains(stdout.String(), `field "memo" is new`) {
		t.Errorf("check after adding a field = %v, %q, want a pass that names it and asks for a new lock", err, stdout.String())
	}

	removed := eventModel(t)
	err := checkLock(removed, path, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "sill model lock") || !strings.Contains(stderr.String(), `type "event": field "venue" was removed`) {
		t.Errorf("check after removing a field = %v, %q, want an error and the type and field", err, stderr.String())
	}
	if err := writeLock(removed, path, &stdout); err != nil {
		t.Fatal(err)
	}
	if err := checkLock(removed, path, &stdout, &stderr); err != nil {
		t.Errorf("check after accepting the removal: %v", err)
	}
	if raw, err := os.ReadFile(path); err != nil || strings.Contains(string(raw), "venue") {
		t.Errorf("new lock = %s, %v, want it without the field", raw, err)
	}
}

func TestModelCheckNamesARemovedTaxonomy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock.json")
	var stdout, stderr bytes.Buffer
	if err := writeLock(testdb.TaxonomyModel(t, testdb.Topic), path, &stdout); err != nil {
		t.Fatal(err)
	}
	if err := checkLock(testdb.TaxonomyModel(t, testdb.Topic), path, &stdout, &stderr); err != nil {
		t.Errorf("check of the same model: %v", err)
	}
	if err := checkLock(testdb.TaxonomyModel(t), path, &stdout, &stderr); err == nil || !strings.Contains(stderr.String(), `taxonomy "topic" was removed`) {
		t.Errorf("check without the taxonomy = %v, %q, want an error that names it", err, stderr.String())
	}
}

func TestModelCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock.json")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"model", "lock", "--file", path}, &stdout, &stderr); code != 0 {
		t.Fatalf("model lock = %d, %s", code, stderr.String())
	}
	if code := Run([]string{"model", "check", "--file", path}, &stdout, &stderr); code != 0 {
		t.Errorf("model check of a fresh lock = %d, %s", code, stderr.String())
	}
	if err := os.WriteFile(path, []byte(`{"types":[{"key":"event"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{"model", "check", "--file", path}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), `type "event" was removed`) {
		t.Errorf("model check after a removed type = %d, %s, want 1 naming the type", code, stderr.String())
	}
	if code := Run([]string{"model", "check", "extra"}, &stdout, &stderr); code != 2 {
		t.Errorf("model check with an argument = %d, want 2", code)
	}
}

func TestModelPrune(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	store := content.NewStore(pool, &testdb.Notifier{}).WithModel(eventModel(t, model.Text("venue")))
	if _, err := store.ImportEntries(t.Context(), []content.ImportEntry{{Input: content.Input{
		Type: "event", Slug: "old", Lang: "en", Title: "Old", Fields: json.RawMessage(`{"venue":"Hall"}`)}}}); err != nil {
		t.Fatal(err)
	}
	stored := func() (raw string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT fields::text FROM entries WHERE slug = 'old'`).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// The CLI's own model declares no event, so the venue is an orphan to it.
	for _, tc := range []struct {
		args         []string
		says, stored string
	}{
		{[]string{"model", "orphans"}, "event  venue  1", `{"venue": "Hall"}`},
		{[]string{"model", "prune"}, "nothing was removed; values `sill model prune --yes` would remove for good: 1\n", `{"venue": "Hall"}`},
		{[]string{"model", "prune", "--yes"}, "values removed from entries, working drafts and releases: 1\n", `{}`},
		{[]string{"model", "orphans"}, "belongs to a declared field", `{}`},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(tc.args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v = %d, %s", tc.args, code, stderr.String())
		}
		if !strings.Contains(stdout.String(), tc.says) {
			t.Errorf("%v printed %q, want %q", tc.args, stdout.String(), tc.says)
		}
		if got := stored(); got != tc.stored {
			t.Errorf("stored fields after %v = %s, want %s", tc.args, got, tc.stored)
		}
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// A prune can stop after some of its batches. Output that fails as well must
// not hide that values are left.
func TestModelPruneReportsItsErrorWhenTheOutputFails(t *testing.T) {
	pool := testdb.Open(t)
	var items []content.ImportEntry
	for i := range 101 {
		items = append(items, content.ImportEntry{Status: "published", Input: content.Input{
			Type: "event", Slug: fmt.Sprintf("old-%d", i), Lang: "en", Title: "Old", Fields: json.RawMessage(`{"venue":"Hall"}`)}})
	}
	if _, err := content.NewStore(pool, &testdb.Notifier{}).WithModel(eventModel(t, model.Text("venue"))).ImportEntries(t.Context(), items); err != nil {
		t.Fatal(err)
	}
	queueDown := errors.New("the queue is down")
	batches := 0
	store := content.NewStore(pool, deploy.NotifierFunc(func(context.Context, pgx.Tx, []string) error {
		if batches++; batches == 2 {
			return queueDown
		}
		return nil
	})).WithModel(eventModel(t, model.Text("place")))
	if err := prune(t.Context(), store, true, brokenPipe{}); !errors.Is(err, queueDown) || !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("prune = %v, want the error of the prune and of the output", err)
	}
}

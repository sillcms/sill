package deploy_test

import (
	"context"
	"testing"
	"time"

	"gocms/api/internal/deploy"
	"gocms/api/internal/menus"
	"gocms/api/internal/testdb"
)

func TestMenuSavePublishesOneNamedChange(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	notifier := &testdb.Notifier{}
	store := menus.NewStore(pool, notifier)
	url := "/"
	if _, err := store.Put(ctx, "header", "en", menus.Input{
		Name:  "Main",
		Items: []menus.Item{{Label: "Home", URL: &url}},
	}); err != nil {
		t.Fatalf("save menu: %v", err)
	}

	var tags []string
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(_ context.Context, event deploy.PublishEvent) error {
		tags = event.Tags
		return nil
	}))
	if err := worker.Work(ctx, staticJob("content_changed")); err != nil {
		t.Fatalf("publish worker: %v", err)
	}
	if len(tags) != 1 || tags[0] != "site" {
		t.Fatalf("published tags = %v, want only site", tags)
	}
	runs, err := deploy.ListRuns(ctx, pool, 10, 0)
	if err != nil {
		t.Fatalf("list deploy runs: %v", err)
	}
	if len(runs) != 1 || runs[0].Actor != nil || runs[0].Summary != "Saved menu 'Main'" {
		t.Fatalf("deploy runs = %+v, want one run naming the menu", runs)
	}
}

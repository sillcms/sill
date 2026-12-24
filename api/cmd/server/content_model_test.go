package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

func TestServerRefusesToStartWithAWrongContentModel(t *testing.T) {
	prevExit, prevLog := exit, slog.Default()
	t.Cleanup(func() { exit = prevExit; slog.SetDefault(prevLog) })
	var log bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	code := 0
	exit = func(status int) { code = status }

	mustContentModel(model.New(model.Type{
		Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar",
		ListColumns: []string{"title"},
		Fields:      []model.Field{model.Text("slug")},
	}))
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	for _, want := range []string{"event", "slug", "the key is reserved"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log = %s, want it to contain %q", log.String(), want)
		}
	}
}

// A server that is restarted again and again because it cannot start would
// otherwise keep the servers that work from building the static site.
func TestServerPublishesItsModelOnlyOnceItListens(t *testing.T) {
	pool := testdb.Open(t)
	forget := func(ctx context.Context) {
		if _, err := pool.Exec(ctx, `DELETE FROM published_content_model`); err != nil {
			t.Error(err)
		}
	}
	forget(t.Context())
	t.Cleanup(func() { forget(context.WithoutCancel(t.Context())) })
	published := func() (hash string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT hash FROM published_content_model`).Scan(&hash); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		return hash
	}
	m, err := model.New()
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	publishModelOnListen(t.Context(), app, content.NewStore(pool, &testdb.Notifier{}).WithModel(m))

	taken, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	quiet := fiber.ListenConfig{DisableStartupMessage: true}
	if err := app.Listen(taken.Addr().String(), quiet); err == nil {
		t.Fatal("the server listens on a port that is taken")
	}
	if got := published(); got != "" {
		t.Errorf("published model = %q after a failed start, want none", got)
	}

	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = app.Listener(free, quiet) // ends with an error when free is closed
	}()
	defer func() {
		_ = free.Close()
		<-stopped
	}()
	want := m.Manifest().ModelHash
	for deadline := time.Now().Add(5 * time.Second); published() != want; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("published model = %q while the server listens, want %q", published(), want)
		}
	}
}

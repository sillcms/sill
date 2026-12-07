package sitecache

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type panickingStore struct {
	Store
	key string
}

func (s panickingStore) Get(ctx context.Context, key string) (Entry, bool, error) {
	if key == s.key {
		panic("secret panic detail")
	}
	return s.Store.Get(ctx, key)
}

func TestFrontDoorRecoversHandlerPanic(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, ""), panickingStore{Store: NewMemoryStore(1 << 20), key: "/boom/"}, nil)

	status, _, body := request(t, app, http.MethodGet, "/boom/", nil)
	if status != http.StatusInternalServerError || strings.Contains(string(body), "secret") {
		t.Fatalf("panicking route = %d %q, want a generic 500", status, body)
	}
	if status, _, _ := request(t, app, http.MethodGet, "/fine/", nil); status != http.StatusOK {
		t.Fatalf("next request = %d, want 200", status)
	}
}

func TestRenderGroupReleasesWaitersAfterPanic(t *testing.T) {
	var group renderGroup
	func() {
		defer func() { _ = recover() }()
		_, _ = group.Do("k", func() (*originResponse, error) { panic("boom") })
	}()

	done := make(chan error, 1)
	go func() {
		_, err := group.Do("k", func() (*originResponse, error) { return &originResponse{status: http.StatusOK}, nil })
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Do after a panic = %v, want the new call to run", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Do after a panic is still blocked on the panicked call")
	}
}

package sitecache

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// brokenStore answers what a store does that cannot keep or show a copy.
type brokenStore struct {
	Store
	setErr, getErr error
}

func (s brokenStore) Set(context.Context, string, Entry) error { return s.setErr }

func (s brokenStore) Get(context.Context, string) (Entry, bool, error) {
	return Entry{}, false, s.getErr
}

func TestAnswerWithoutACopyIsKeptOnlyIfNoPurgeCame(t *testing.T) {
	down := errors.New("store is down")
	for name, broken := range map[string]brokenStore{
		"not stored":    {setErr: down},
		"not read back": {getErr: down},
		"dropped":       {},
	} {
		for _, purged := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				broken.Store = NewMemoryStore(1 << 20)
				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if purged {
						if err := broken.PurgeTags(context.Background(), []string{"entry:one"}); err != nil {
							t.Errorf("purge: %v", err)
						}
					}
					w.Header().Set("Content-Type", "text/html")
					w.Header().Set("X-Cache-Tags", "entry:one, site")
					_, _ = io.WriteString(w, "page")
				}))
				t.Cleanup(origin.Close)
				app, err := NewApp(Config{Origin: origin.URL, Cache: broken, Timeout: time.Second, CDNTagHeader: "Cache-Tag"})
				if err != nil {
					t.Fatal(err)
				}
				status, header, _ := request(t, app, http.MethodGet, "/hello/", nil)
				if got := header.Get("Cache-Control"); status != http.StatusOK || (got == "no-store") != purged {
					t.Errorf("purged %v: status %d with Cache-Control %q", purged, status, got)
				}
			})
		}
	}
}

// In a deployment, the old renderer can finish an answer after the new one gave
// its first. Its pages must not count as current again.
func TestLateAnswerOfTheOldRendererBuildIsNotCurrent(t *testing.T) {
	asked, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	build, renders := "one", map[string]int{}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		own := build
		renders[r.URL.Path]++
		mu.Unlock()
		if r.URL.Path == "/slow/" {
			close(asked)
			<-release
		}
		w.Header().Set("X-Sill-Build", own)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, own)
	}))
	defer origin.Close()
	app, err := NewApp(Config{Origin: origin.URL, Cache: NewMemoryStore(1 << 20), Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	request(t, app, http.MethodGet, "/hello/", nil)
	slow := make(chan error, 1)
	go func() {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, "/slow/", nil), fiber.TestConfig{Timeout: 10 * time.Second})
		if err == nil {
			err = res.Body.Close()
		}
		slow <- err
	}()
	<-asked
	mu.Lock()
	build = "two"
	mu.Unlock()
	request(t, app, http.MethodGet, "/new/", nil)
	close(release)
	if err := <-slow; err != nil {
		t.Fatal(err)
	}
	if _, _, body := request(t, app, http.MethodGet, "/hello/", nil); string(body) != "two" {
		t.Errorf("after the late answer the page of build %q is served, want two", body)
	}
	request(t, app, http.MethodGet, "/new/", nil)
	mu.Lock()
	defer mu.Unlock()
	if renders["/new/"] != 1 {
		t.Errorf("the page of build two was rendered %d times, want 1", renders["/new/"])
	}
}

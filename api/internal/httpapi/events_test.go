package httpapi_test

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

// eventServer runs app on a real loopback listener so tests can read the SSE
// stream incrementally; app.Test cannot return a response before it ends.
func eventServer(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	return "http://" + ln.Addr().String()
}

type sseMsg struct {
	event string
	data  string
	retry string
}

// openEvents connects to the admin event stream and returns a channel of
// parsed SSE blocks.
func openEvents(t *testing.T, base string, header http.Header) (*http.Response, chan sseMsg) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/api/v1/admin/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect event stream: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("event stream status = %d, want 200", resp.StatusCode)
	}
	msgs := make(chan sseMsg, 32)
	go func() {
		defer close(msgs)
		r := bufio.NewReader(resp.Body)
		for {
			var m sseMsg
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				line = strings.TrimRight(line, "\r\n")
				if line == "" {
					break
				}
				if v, ok := strings.CutPrefix(line, "event: "); ok {
					m.event = v
				}
				if v, ok := strings.CutPrefix(line, "data: "); ok {
					m.data = v
				}
				if v, ok := strings.CutPrefix(line, "retry: "); ok {
					m.retry = v
				}
			}
			msgs <- m
		}
	}()
	return resp, msgs
}

func nextSSE(t *testing.T, msgs chan sseMsg) sseMsg {
	t.Helper()
	select {
	case m, ok := <-msgs:
		if !ok {
			t.Fatal("event stream closed")
		}
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for an SSE event")
		return sseMsg{}
	}
}

func eventHeader(headers ...string) http.Header {
	h := http.Header{"Accept": {"text/event-stream"}}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	return h
}

func TestEventStreamRequiresAuth(t *testing.T) {
	app, _ := newApp(t)
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/events", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", status)
	}
}

func TestEventStreamRequiresEventStreamAccept(t *testing.T) {
	app, _ := newApp(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/events", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Accept", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotAcceptable {
		t.Fatalf("status = %d, want 406", resp.StatusCode)
	}
}

func TestEventStreamForbidsCrossSiteCookieAuth(t *testing.T) {
	app, pool := newApp(t)
	_, _, session := passwordUser(t, app, pool, auth.RoleAdministrator)

	for _, site := range []string{"cross-site", "same-site"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/events", nil)
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Sec-Fetch-Site", site)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusForbidden {
			_ = resp.Body.Close()
			t.Fatalf("Sec-Fetch-Site %s status = %d, want 403", site, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
}

func TestEventStreamForbidsCrossOriginWithoutFetchMetadata(t *testing.T) {
	app, pool := newApp(t)
	_, _, session := passwordUser(t, app, pool, auth.RoleAdministrator)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/events", nil)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session})
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin Origin status = %d, want 403", resp.StatusCode)
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("rejected request set cookies %v; the origin check must run before session lookup", resp.Cookies())
	}
}

func TestEventStreamDeliversBroadcastsHeartbeatsAndLifetimeClose(t *testing.T) {
	hub := adminevents.NewHub()
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.Events = hub
		d.EventHeartbeat = 40 * time.Millisecond
		d.EventMaxLifetime = 800 * time.Millisecond
	})
	base := eventServer(t, app)

	resp, msgs := openEvents(t, base, eventHeader("Authorization", "Bearer "+adminToken))
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if got := resp.Header.Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("X-Accel-Buffering = %q", got)
	}
	if m := nextSSE(t, msgs); m.retry != "2000" {
		t.Fatalf("first block = %+v, want retry directive", m)
	}
	if m := nextSSE(t, msgs); m.event != adminevents.TypeConnected {
		t.Fatalf("first event = %q, want connected", m.event)
	}

	entryID := uuid.New()
	version := 3
	hub.Broadcast(adminevents.Event{Type: adminevents.TypeEntryChanged, EntryID: &entryID, Version: &version})
	for {
		m := nextSSE(t, msgs)
		if m.event != adminevents.TypeEntryChanged {
			continue // heartbeats may interleave
		}
		var data adminevents.WireEvent
		if err := json.Unmarshal([]byte(m.data), &data); err != nil {
			t.Fatalf("decode event data %q: %v", m.data, err)
		}
		if data.EntryID == nil || *data.EntryID != entryID || data.Version == nil || *data.Version != version {
			t.Fatalf("data = %s, want entry %s v%d", m.data, entryID, version)
		}
		break
	}

	seenHeartbeat := false
	deadline := time.Now().Add(2 * time.Second)
	for !seenHeartbeat && time.Now().Before(deadline) {
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatal("stream closed before heartbeat")
			}
			seenHeartbeat = m.event == adminevents.TypeHeartbeat
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for heartbeat")
		}
	}
	if !seenHeartbeat {
		t.Fatal("no heartbeat event received")
	}

	// EventMaxLifetime must end the stream so clients reconnect and re-auth,
	// with rotate as the last event before the planned close.
	last := ""
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case m, ok := <-msgs:
			if !ok {
				if last != adminevents.TypeRotate {
					t.Fatalf("last event before lifetime close = %q, want %q", last, adminevents.TypeRotate)
				}
				return
			}
			last = m.event
		case <-deadlineAfter(deadline):
		}
	}
	t.Fatal("stream still open past EventMaxLifetime")
}

func deadlineAfter(d time.Time) <-chan time.Time {
	return time.After(time.Until(d))
}

func TestEventStreamFiltersEventsByRole(t *testing.T) {
	hub := adminevents.NewHub()
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Events = hub
		d.EventHeartbeat = 40 * time.Millisecond
		d.EventMaxLifetime = 500 * time.Millisecond
	})
	base := eventServer(t, app)

	// Contributors read only their own entries.
	contributorID := testdb.User(t, pool, "contributor")
	plaintext, _, err := auth.NewStore(pool).CreateToken(t.Context(), contributorID, "test", nil)
	if err != nil {
		t.Fatalf("create contributor token: %v", err)
	}
	_, msgs := openEvents(t, base, eventHeader("Authorization", "Bearer "+plaintext))
	if m := nextSSE(t, msgs); m.retry != "2000" {
		t.Fatalf("first block = %+v, want retry directive", m)
	}
	if m := nextSSE(t, msgs); m.event != adminevents.TypeConnected {
		t.Fatalf("first event = %q, want connected", m.event)
	}

	otherAuthor := uuid.New()
	hub.Broadcast(adminevents.Event{Type: adminevents.TypeEntryChanged, AuthorID: &otherAuthor})
	own := uuid.New()
	hub.Broadcast(adminevents.Event{Type: adminevents.TypeEntryChanged, AuthorID: &contributorID, EntryID: &own})

	for {
		m := nextSSE(t, msgs)
		if m.event == adminevents.TypeHeartbeat {
			continue
		}
		if m.event != adminevents.TypeEntryChanged {
			t.Fatalf("unexpected event %q", m.event)
		}
		var data adminevents.WireEvent
		if err := json.Unmarshal([]byte(m.data), &data); err != nil {
			t.Fatalf("decode event data %q: %v", m.data, err)
		}
		if data.EntryID == nil || *data.EntryID != own {
			t.Fatalf("data = %s, want only the contributor's own entry %s", m.data, own)
		}
		break
	}
}

func TestEventStreamClosesOnRevokedToken(t *testing.T) {
	hub := adminevents.NewHub()
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Events = hub
		d.EventHeartbeat = 40 * time.Millisecond
	})
	base := eventServer(t, app)

	authStore := auth.NewStore(pool)
	userID := testdb.User(t, pool, "editor")
	plaintext, token, err := authStore.CreateToken(t.Context(), userID, "test", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	_, msgs := openEvents(t, base, eventHeader("Authorization", "Bearer "+plaintext))
	nextSSE(t, msgs) // retry
	nextSSE(t, msgs) // connected

	if _, err := authStore.RevokeToken(t.Context(), userID, token.ID); err != nil {
		t.Fatalf("revoke token: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case _, ok := <-msgs:
			if !ok {
				return // heartbeat auth check closed the stream
			}
		case <-deadlineAfter(deadline):
		}
	}
	t.Fatal("stream stayed open after its token was revoked")
}

func TestEventStreamClosesWhenTheSessionCheckKeepsFailing(t *testing.T) {
	authPool := testdb.Open(t)
	hub := adminevents.NewHub()
	app, _ := newApp(t, func(d *httpapi.Deps) {
		d.Events = hub
		// Long enough for the pool to close before the first check.
		d.EventHeartbeat = 500 * time.Millisecond
		d.Auth = auth.NewStore(authPool)
	})
	base := eventServer(t, app)
	_, msgs := openEvents(t, base, eventHeader("Authorization", "Bearer "+adminToken))
	nextSSE(t, msgs) // retry
	nextSSE(t, msgs) // connected

	authPool.Close() // every later check fails with an error, not a refusal
	heartbeats := 0
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				if heartbeats == 0 {
					t.Fatal("stream closed on the first failed check, want one tolerated")
				}
				return
			}
			if m.event == adminevents.TypeHeartbeat {
				heartbeats++
			}
			if heartbeats > 1 {
				t.Fatalf("stream stayed open through %d failed session checks, want it closed on the second", heartbeats)
			}
		case <-timeout:
			t.Fatal("stream neither closed nor sent a heartbeat")
		}
	}
}

func TestEventStreamOriginFallback(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.Auth.AdminURL = "https://admin.example.test:443/panel"
	})
	_, _, session := passwordUser(t, app, pool, auth.RoleAdministrator)
	for _, tc := range []struct {
		name, host, origin string
		refused            bool
	}{
		{"same origin as the request", "internal:8080", "http://internal:8080", false},
		{"another scheme on the request's host", "internal:8080", "https://internal:8080", true},
		{"the admin's origin behind a proxy that rewrites Host", "internal:8080", "https://admin.example.test", false},
		{"the request's host with its default port", "admin.internal:80", "http://admin.internal", false},
		{"another port on the admin's host", "internal:8080", "https://admin.example.test:8443", true},
		{"the admin's host over http", "internal:8080", "http://admin.example.test", true},
		{"another host", "internal:8080", "https://evil.example", true},
		{"an opaque origin", "internal:8080", "null", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/events", nil)
			req.Host = tc.host
			// Past the origin check, this Accept answers 406 instead of a stream.
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Origin", tc.origin)
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session})
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			want := http.StatusNotAcceptable
			if tc.refused {
				want = http.StatusForbidden
			}
			if resp.StatusCode != want {
				t.Fatalf("Origin %s on host %s = %d, want %d", tc.origin, tc.host, resp.StatusCode, want)
			}
		})
	}
}

func TestEventStreamClosesWhenNetworkNoLongerAllowed(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	saved, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "loopback", Name: "Loopback", Range: "127.0.0.1/32", Use: "all"}}, uuid.Nil, uuid.Nil, "127.0.0.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	follower := netaccess.NewFollower(store, nil)
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, _ := newAppWithPool(t, pool, func(d *httpapi.Deps) {
		d.NetworkAccess = follower
		d.EventHeartbeat = 30 * time.Millisecond
	})
	base := eventServer(t, app)
	_, msgs := openEvents(t, base, eventHeader("Authorization", "Bearer "+adminToken))
	nextSSE(t, msgs) // retry
	nextSSE(t, msgs) // connected

	if _, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, saved.Version, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	if err := follower.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case _, ok := <-msgs:
			if !ok {
				return
			}
		case <-deadlineAfter(deadline):
		}
	}
	t.Fatal("stream stayed open after its address left the allowed networks")
}

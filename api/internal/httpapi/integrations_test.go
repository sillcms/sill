package httpapi_test

import (
	"net/http"
	"testing"

	"gocms/api/internal/integrations"
)

func TestIntegrationDirectory(t *testing.T) {
	app, pool := newApp(t)
	if _, err := pool.Exec(t.Context(), `DELETE FROM integrations`); err != nil {
		t.Fatal(err)
	}

	status, body := request(t, app, http.MethodGet, "/api/v1/admin/integrations", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("empty directory status = %d body %s", status, body)
	}
	dir := dataOf[integrations.Directory](t, body)
	if len(dir.Items) != len(integrations.Providers) || dir.Counts.NotConnected != len(integrations.Providers) || dir.Counts.Connected != 0 {
		t.Fatalf("empty directory = %+v, want every provider not connected", dir)
	}

	if _, err := pool.Exec(t.Context(), `
		INSERT INTO integrations (provider, status, summary, last_checked_at) VALUES
		('slack', 'connected', 'Workspace Acme, 3 channels', now()),
		('analytics', 'attention', 'No visits arriving', now() - interval '2 days'),
		('crowdin', 'connected', 'Project Site', NULL),
		('retired', 'connected', 'Gone', now())`); err != nil {
		t.Fatal(err)
	}

	editor := roleToken(t, pool, "editor")
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations", editor, "")
	if status != http.StatusOK {
		t.Fatalf("editor directory status = %d body %s", status, body)
	}
	dir = dataOf[integrations.Directory](t, body)
	want := integrations.Counts{Connected: 2, Attention: 1, NotConnected: 1, Total: 4}
	if dir.Counts != want {
		t.Fatalf("counts = %+v, want %+v", dir.Counts, want)
	}
	got := map[string]integrations.Integration{}
	for _, i := range dir.Items {
		got[i.Key] = i
	}
	if _, ok := got["retired"]; ok {
		t.Fatal("directory lists a provider outside the catalog")
	}
	for key, wantStale := range map[string]bool{"slack": false, "analytics": true, "crowdin": true, "lokalise": false} {
		if got[key].Stale != wantStale {
			t.Errorf("%s stale = %v, want %v", key, got[key].Stale, wantStale)
		}
	}
	if s := got["slack"]; s.Status != integrations.StatusConnected || s.Summary != "Workspace Acme, 3 channels" || s.LastCheckedAt == nil || s.Name != "Slack" {
		t.Errorf("slack = %+v", s)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations?status=connected&category=translation", editor, "")
	if status != http.StatusOK {
		t.Fatalf("filtered status = %d body %s", status, body)
	}
	dir = dataOf[integrations.Directory](t, body)
	if len(dir.Items) != 1 || dir.Items[0].Key != "crowdin" || dir.Counts != want {
		t.Fatalf("filtered directory = %+v, want only crowdin and unfiltered counts", dir)
	}
	status, body = request(t, app, http.MethodGet, "/api/v1/admin/integrations?status=attention&category=messaging", editor, "")
	if dir = dataOf[integrations.Directory](t, body); status != http.StatusOK || dir.Items == nil || len(dir.Items) != 0 {
		t.Fatalf("no-match filter status = %d body %s, want 200 and an empty items array", status, body)
	}

	for _, q := range []string{"status=broken", "category=nope"} {
		if status, body := request(t, app, http.MethodGet, "/api/v1/admin/integrations?"+q, adminToken, ""); status != http.StatusUnprocessableEntity {
			t.Errorf("%s status = %d body %s, want 422", q, status, body)
		}
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/integrations", roleToken(t, pool, "author"), ""); status != http.StatusForbidden {
		t.Fatalf("author status = %d, want 403", status)
	}
}

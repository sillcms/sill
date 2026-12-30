package httpapi_test

import (
	"net/http"
	"testing"
)

// The path of a missing page arrives percent-encoded, and the audit row names
// the path that was ignored.
func TestAuditLogNamesTheIgnoredPathDecoded(t *testing.T) {
	app, pool := newApp(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO not_found_log (path, hits, first_seen, last_seen)
		VALUES ('/old page/', 1, now(), now()) ON CONFLICT (path) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/not-found/%2Fold%20page%2F/ignore", adminToken, "")
	if status != http.StatusNoContent {
		t.Fatalf("ignore = %d %s, want 204", status, raw)
	}
	if row := auditRows(t, pool)[0]; row.Action != "redirects.not_found_ignore" || row.ObjectID != "/old page/" {
		t.Fatalf("audit row = %s of %q, want redirects.not_found_ignore of %q", row.Action, row.ObjectID, "/old page/")
	}
}

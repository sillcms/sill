package httpapi

import (
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// Every admin write either records a stable action or says why it is out of
// the audit log. The key is method and route template, not a request URL.
func TestAuditRouteTableCoversAdminWrites(t *testing.T) {
	covered := map[string]bool{}
	for _, route := range New(Deps{TwoFactorEnabled: true}).GetRoutes() {
		if !strings.HasPrefix(route.Path, "/api/v1/admin/") || route.Method == fiber.MethodGet || route.Method == fiber.MethodHead || route.Method == fiber.MethodOptions {
			continue
		}
		key := route.Method + " " + route.Path
		covered[key] = true
		entry, ok := auditRoutes[key]
		if !ok {
			t.Errorf("%s has no audit action or exclusion", key)
			continue
		}
		if entry.exclude == "" && (entry.action == "" || entry.kind == "") {
			t.Errorf("%s has an incomplete audit action", key)
		}
	}
	for key := range auditRoutes {
		if !covered[key] {
			t.Errorf("audit table has %s, which is not an admin write route", key)
		}
	}
}

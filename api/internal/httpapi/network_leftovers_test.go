package httpapi_test

import (
	"net"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/netaccess"
)

func TestNetworkAccessCheckRefusesTrustedProxyAddress(t *testing.T) {
	var store *netaccess.Store
	app, _ := newApp(t, func(d *httpapi.Deps) {
		store = netaccess.NewStore(d.Pool, nil)
		d.NetworkAccessStore = store
		_, proxy, err := net.ParseCIDR("192.0.2.2/32")
		if err != nil {
			t.Fatal(err)
		}
		d.TrustedProxies = []*net.IPNet{proxy}
	})
	if _, err := store.Save(t.Context(), "watch", officeNetwork, uuid.Nil, uuid.Nil, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	status, body := request(t, app, "POST", "/api/v1/admin/security/network-access/check", adminToken, `{"address":"192.0.2.2"}`)
	if status != 200 || !strings.Contains(string(body), `"allowed_for_people":false`) || !strings.Contains(string(body), `"allowed_for_tokens":false`) {
		t.Fatalf("check = %d %s, want both callers refused", status, body)
	}
}

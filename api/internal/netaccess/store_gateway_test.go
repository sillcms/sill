package netaccess_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

func gatewaySettings(mode string) netaccess.Gateway {
	return netaccess.Gateway{Mode: mode, Provider: "google_iap", Audience: "/projects/123/apps/456"}
}

func TestStoreGatewayRoundTripAndLegacyRows(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	networks := []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}
	saved, err := store.SaveWithGateway(t.Context(), "watch", networks, ptr(gatewaySettings("on")), uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Gateway != gatewaySettings("on") {
		t.Fatalf("saved gateway = %+v", saved.Gateway)
	}
	if saved.ConfirmBy == nil || saved.Former == nil {
		t.Fatalf("turning the gateway on started no confirmation: %+v", saved)
	}
	read, err := store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if read.Gateway != gatewaySettings("on") || read.Former.Gateway.Mode != "off" {
		t.Fatalf("read gateway = %+v former %+v", read.Gateway, read.Former.Gateway)
	}

	networks[0].Name = "Head office"
	kept, err := store.Save(t.Context(), "watch", networks, read.Version, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Gateway != gatewaySettings("on") {
		t.Fatalf("a save without gateway changed it to %+v", kept.Gateway)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE network_access SET networks = '[{"id":"legacy","name":"Legacy","range":"192.0.2.0/24","use":"all"}]', former = '{"mode":"watch","networks":[]}', gateway = DEFAULT`); err != nil {
		t.Fatal(err)
	}
	legacy, err := store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Gateway.Mode != "off" || legacy.Former == nil || legacy.Former.Gateway.Mode != "off" {
		t.Fatalf("legacy gateway modes = %q and %q, want off", legacy.Gateway.Mode, legacy.Former.Gateway.Mode)
	}
}

func TestStoreGatewayChangeWhileOnWaits(t *testing.T) {
	pool := testdb.Open(t)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	store := netaccess.NewStore(pool, func() time.Time { return now })
	networks := []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}
	first, err := store.SaveWithGateway(t.Context(), "watch", networks, ptr(gatewaySettings("on")), uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := store.Confirm(t.Context(), first.Version, "192.0.2.1", uuid.Nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	changedGateway := gatewaySettings("on")
	changedGateway.Audience = "/projects/123/apps/789"
	changed, err := store.SaveWithGateway(t.Context(), "watch", networks, ptr(changedGateway), confirmed.Version, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if changed.ConfirmBy == nil || changed.Former == nil || changed.Former.Gateway != gatewaySettings("on") {
		t.Fatalf("changing the gateway while on = %+v, want a wait with the old gateway", changed)
	}
	now = now.Add(11 * time.Minute)
	if got := changed.Effective(now); got.Gateway != gatewaySettings("on") {
		t.Fatalf("expired gateway = %+v, want the former one", got.Gateway)
	}

	off := netaccess.Gateway{Mode: "off"}
	offState, err := store.SaveWithGateway(t.Context(), "watch", networks, ptr(off), changed.Version, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if offState.ConfirmBy != nil {
		t.Fatalf("turning the gateway off started a wait: %+v", offState)
	}
	watch := gatewaySettings("watch")
	watchState, err := store.SaveWithGateway(t.Context(), "watch", networks, ptr(watch), offState.Version, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if watchState.ConfirmBy != nil {
		t.Fatalf("watch started a wait: %+v", watchState)
	}
}

func ptr[T any](v T) *T { return &v }

func TestConfirmAGatewayOnlyRuleFromAProxyAddress(t *testing.T) {
	pool := testdb.Open(t)
	store := netaccess.NewStore(pool, nil)
	settings := netaccess.Gateway{Mode: "on", Provider: "cloudflare_access", TeamDomain: "team.cloudflareaccess.com", Audience: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	state, err := store.SaveWithGateway(t.Context(), "off", nil, &settings, uuid.Nil, uuid.Nil, "192.0.2.2", nil)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := store.Confirm(t.Context(), state.Version, "192.0.2.2", uuid.Nil, []netip.Prefix{netip.MustParsePrefix("192.0.2.2/32")})
	if err != nil || confirmed.ConfirmBy != nil || confirmed.Gateway != settings {
		t.Fatalf("Confirm = %+v, %v; the networks are off, so the address plays no part", confirmed, err)
	}
}

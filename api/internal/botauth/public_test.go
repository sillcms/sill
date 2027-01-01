package botauth_test

import (
	"net/netip"
	"testing"

	"gocms/api/internal/botauth"
)

func TestAzuresInternalAddressIsNotPublic(t *testing.T) {
	if botauth.IsPublicAddr(netip.MustParseAddr("168.63.129.16")) {
		t.Fatal("168.63.129.16 counts as public, but it answers inside Azure only")
	}
}

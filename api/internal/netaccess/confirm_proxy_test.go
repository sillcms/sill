package netaccess_test

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/google/uuid"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

func TestConfirmRefusesNewTrustedProxy(t *testing.T) {
	for _, address := range []string{"192.0.2.2", "::ffff:192.0.2.2"} {
		t.Run(address, func(t *testing.T) {
			pool := testdb.Open(t)
			store := netaccess.NewStore(pool, nil)
			state, err := store.Save(t.Context(), "on", []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
			if err != nil {
				t.Fatal(err)
			}
			trusted := []netip.Prefix{netip.MustParsePrefix("192.0.2.2/32")}
			if _, err := store.Confirm(t.Context(), state.Version, address, uuid.Nil, trusted); !errors.Is(err, netaccess.ErrWouldLockOut) {
				t.Fatalf("Confirm proxy = %v, want ErrWouldLockOut", err)
			}
			after, err := store.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if after.Version != state.Version || after.ConfirmBy == nil {
				t.Fatalf("refused confirmation changed state: %+v", after)
			}
			if _, err := store.Confirm(t.Context(), state.Version, "192.0.2.1", uuid.Nil, trusted); err != nil {
				t.Fatalf("confirm actual caller: %v", err)
			}
		})
	}
}

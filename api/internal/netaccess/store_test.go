package netaccess_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/testdb"
)

func TestStoreConfirmationDeadline(t *testing.T) {
	pool := testdb.Open(t)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	s := netaccess.NewStore(pool, func() time.Time { return now })
	initial, err := s.Read(t.Context())
	if err != nil || initial.Mode != "off" || initial.Version != uuid.Nil {
		t.Fatalf("initial = %+v, %v", initial, err)
	}
	inputs := []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}
	on, err := s.Save(t.Context(), "on", inputs, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if on.ConfirmBy == nil || !on.ConfirmBy.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("deadline = %v", on.ConfirmBy)
	}
	if _, err := s.Save(t.Context(), "off", nil, uuid.Nil, uuid.Nil, "192.0.2.1", nil); !errors.Is(err, netaccess.ErrChanged) {
		t.Fatalf("stale write = %v", err)
	}
	now = now.Add(5 * time.Minute)
	inputs[0].Name = "Renamed"
	second, err := s.Save(t.Context(), "on", inputs, on.Version, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Former == nil || second.Former.Mode != "off" {
		t.Fatalf("former = %+v", second.Former)
	}
	restarted := netaccess.NewStore(pool, func() time.Time { return now })
	stored, err := restarted.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Minute)
	if got := stored.Effective(now); got.Mode != "off" {
		t.Fatalf("expired mode = %q", got.Mode)
	}
	rolled, err := restarted.Revert(t.Context(), second.Version)
	if err != nil || rolled.Mode != "off" || rolled.ConfirmBy != nil {
		t.Fatalf("revert = %+v, %v", rolled, err)
	}
	if _, err := s.Revert(t.Context(), second.Version); !errors.Is(err, netaccess.ErrChanged) {
		t.Fatalf("second revert = %v", err)
	}
	if _, err := s.Save(t.Context(), "on", inputs, rolled.Version, uuid.Nil, "198.51.100.1", nil); !errors.Is(err, netaccess.ErrWouldLockOut) {
		t.Fatalf("lockout = %v", err)
	}
	on, err = s.Save(t.Context(), "on", inputs, rolled.Version, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(t.Context(), on.Version, "198.51.100.1", uuid.Nil, nil); !errors.Is(err, netaccess.ErrWouldLockOut) {
		t.Fatalf("outside confirm = %v", err)
	}
	confirmed, err := s.Confirm(t.Context(), on.Version, "192.0.2.1", uuid.Nil, nil)
	if err != nil || confirmed.ConfirmBy != nil {
		t.Fatalf("confirm = %+v, %v", confirmed, err)
	}
	now = now.Add(time.Hour)
	if confirmed.Effective(now).Mode != "on" {
		t.Fatal("confirmed rule expired")
	}
}

func TestStoreRevertAuditsSystem(t *testing.T) {
	pool := testdb.Open(t)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	s := netaccess.NewStore(pool, func() time.Time { return now })
	inputs := []netaccess.NetworkInput{{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"}}
	watch, err := s.Save(t.Context(), "watch", inputs, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	inputs[0].Name = "New office"
	on, err := s.Save(t.Context(), "on", inputs, watch.Version, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Minute)
	if _, err := s.Revert(t.Context(), on.Version); err != nil {
		t.Fatal(err)
	}
	var actor *uuid.UUID
	var via, objectID, objectName string
	var changes int
	err = pool.QueryRow(t.Context(), `SELECT user_id, via, object_id, object_name, changes FROM audit_log WHERE action = 'network_access.reverted'`).Scan(&actor, &via, &objectID, &objectName, &changes)
	if err != nil {
		t.Fatal(err)
	}
	if actor != nil {
		t.Fatalf("reverted actor = %v, want the system", actor)
	}
	if via != "system" || objectID != "network-access" || objectName != "networks watch, gateway off" || changes != 1 {
		t.Fatalf("reverted audit = via %q object %q name %q changes %d", via, objectID, objectName, changes)
	}
}

func TestStoreSaveKeepsWhenANetworkWasLastUsed(t *testing.T) {
	pool := testdb.Open(t)
	s := netaccess.NewStore(pool, nil)
	in := []netaccess.NetworkInput{
		{ID: "office", Name: "Office", Range: "192.0.2.0/24", Use: "all"},
		{ID: "moved", Name: "Moved", Range: "198.51.100.0/24", Use: "all"},
	}
	state, err := s.Save(t.Context(), "watch", in, uuid.Nil, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := netaccess.NewCounter(pool)
	c.Used("office", time.Now())
	c.Used("moved", time.Now())
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	in[0].Name, in[1].Range = "Head office", "203.0.113.0/24"
	state, err = s.Save(t.Context(), "on", in, state.Version, uuid.Nil, "192.0.2.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if state.Networks[0].LastUsedAt == nil {
		t.Error("a renamed network lost its last use")
	}
	if state.Networks[1].LastUsedAt != nil {
		t.Error("a network with another range kept the use of its former range")
	}
}

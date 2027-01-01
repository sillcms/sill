package subjects_test

import (
	"fmt"
	"testing"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/netaccess/subjects"
	"gocms/api/internal/testdb"
)

func TestLookupUsesClockForFivePerSecond(t *testing.T) {
	pool := testdb.Open(t)
	credentials := auth.NewStore(pool)
	token, _, err := credentials.CreateToken(t.Context(), testdb.User(t, pool, "administrator"), "Builder", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	lookup := subjects.New(credentials, nil)
	lookup.Now = func() time.Time { return now }
	for i := range 6 {
		want := "Builder"
		if i == 5 {
			want = ""
		}
		if got := lookup.Name(t.Context(), fmt.Sprintf("192.0.2.%d", i+1), "Bearer "+token, ""); got != want {
			t.Fatalf("lookup %d = %q, want %q", i, got, want)
		}
	}
	now = now.Add(time.Second)
	if got := lookup.Name(t.Context(), "192.0.2.6", "Bearer "+token, ""); got != "Builder" {
		t.Fatalf("next second = %q, want Builder", got)
	}
}

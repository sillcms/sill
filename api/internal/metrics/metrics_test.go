package metrics

import "testing"

func TestNilProvider(t *testing.T) {
	got, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.ObserveJobs(nil); err != nil {
		t.Fatal(err)
	}
	if err := got.ObservePool(nil); err != nil {
		t.Fatal(err)
	}
	if got.JobMiddleware() != nil {
		t.Fatal("nil provider wrapped workers")
	}
	if got != nil {
		t.Fatal("nil provider registered instruments")
	}
}

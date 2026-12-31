package metrics

import "testing"

func TestNilProviderStartsNoopInstruments(t *testing.T) {
	got, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("nil provider made no instruments")
	}
	if err := got.ObserveJobs(nil); err != nil {
		t.Fatal(err)
	}
	if err := got.ObservePool(nil); err != nil {
		t.Fatal(err)
	}
	if got.JobMiddleware() == nil {
		t.Fatal("nil provider did not wrap workers")
	}
}

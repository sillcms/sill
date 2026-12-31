package metrics

import "testing"

func TestNilProvider(t *testing.T) {
	got, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatal("nil provider registered instruments")
	}
}

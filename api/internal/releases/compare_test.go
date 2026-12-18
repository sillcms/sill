package releases

import (
	"encoding/json"
	"testing"
)

func TestJSONEqual(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{"spacing and key order", `{"a":1,"b":[2]}`, `{ "b": [2], "a": 1 }`, true},
		{"changed text", `{"a":"x"}`, `{"a":"y"}`, false},
		{"integers past float64 precision", `{"n":9007199254740992}`, `{"n":9007199254740993}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := jsonEqual(json.RawMessage(tt.a), json.RawMessage(tt.b)); got != tt.want {
				t.Fatalf("jsonEqual(%s, %s) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

package slug

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
)

type sharedCases struct {
	Canonical []struct {
		Name       string `json:"name"`
		Input      string `json:"input"`
		Canonical  string `json:"canonical"`
		Encoded    string `json:"encoded"`
		Valid      bool   `json:"valid"`
		Decomposed bool   `json:"decomposed"`
	} `json:"canonical"`
	Titles []struct {
		Name  string `json:"name"`
		Title string `json:"title"`
		Slug  string `json:"slug"`
	} `json:"titles"`
	Latin []struct {
		Letter string `json:"letter"`
		ASCII  string `json:"ascii"`
	} `json:"latin"`
	Ignorable []struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"ignorable"`
}

func readSharedCases(t *testing.T) sharedCases {
	t.Helper()
	raw, err := os.ReadFile("../../../shared/slug-cases.json")
	if err != nil {
		t.Fatalf("read shared slug cases: %v", err)
	}
	var cases sharedCases
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("parse shared slug cases: %v", err)
	}
	return cases
}

func TestCanonicalSharedCases(t *testing.T) {
	for _, tc := range readSharedCases(t).Canonical {
		t.Run(tc.Name, func(t *testing.T) {
			input := tc.Input
			if tc.Decomposed {
				input = "cafe\u0301-u\u0308ber"
			}
			got, err := Canonical(input)
			if tc.Valid {
				if err != nil {
					t.Fatalf("Canonical(%q) error = %v", input, err)
				}
				if got != tc.Canonical {
					t.Errorf("Canonical(%q) = %q, want %q", input, got, tc.Canonical)
				}
				if encoded := Encode(got); encoded != tc.Encoded {
					t.Errorf("Encode(%q) = %q, want %q", got, encoded, tc.Encoded)
				}
			} else if err == nil {
				t.Errorf("Canonical(%q) = %q, nil; want an error", input, got)
			}
		})
	}
}

func TestFromTitleSharedCases(t *testing.T) {
	for _, tc := range readSharedCases(t).Titles {
		t.Run(tc.Name, func(t *testing.T) {
			if got := FromTitle(tc.Title); got != tc.Slug {
				t.Errorf("FromTitle(%q) = %q, want %q", tc.Title, got, tc.Slug)
			}
		})
	}
}

func TestFromTitleSpellsSharedLatinLetters(t *testing.T) {
	for _, tc := range readSharedCases(t).Latin {
		if got := FromTitle(tc.Letter); got != tc.ASCII {
			t.Errorf("FromTitle(%q) = %q, want %q", tc.Letter, got, tc.ASCII)
		}
	}
}

// The shared list is Unicode's default-ignorable code points: each draws
// nothing, so an address holding one looks like another or like none.
func TestCanonicalRefusesSharedIgnorables(t *testing.T) {
	var accepted []string
	for _, span := range readSharedCases(t).Ignorable {
		from, errFrom := strconv.ParseInt(span.From, 16, 32)
		to, errTo := strconv.ParseInt(span.To, 16, 32)
		if errFrom != nil || errTo != nil {
			t.Fatalf("bad range %q-%q", span.From, span.To)
		}
		for r := rune(from); r <= rune(to); r++ {
			for _, input := range []string{string(r), "a" + string(r) + "b", "ab" + string(r)} {
				if got, err := Canonical(input); err == nil {
					accepted = append(accepted, fmt.Sprintf("%+q", got))
				}
			}
		}
	}
	if len(accepted) != 0 {
		t.Errorf("Canonical accepted %d spellings holding an ignorable, first %s", len(accepted), accepted[0])
	}
}

func TestValidMeansCanonical(t *testing.T) {
	if Valid("CAFÉ") {
		t.Error("Valid(CAFÉ) = true, want false for a noncanonical spelling")
	}
	if !Valid("café") {
		t.Error("Valid(café) = false, want true for its canonical spelling")
	}
}

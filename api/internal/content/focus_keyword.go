package content

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"gocms/api/internal/model"
)

// MaxFocusKeyword is the longest focus keyword an entry accepts, in characters.
const MaxFocusKeyword = 100

// focusKeywordKey is where an entry's stored custom fields hold its focus
// keyword, so working drafts, revisions and release pins carry it too. The
// model refuses a field key that starts with "_", so no type can declare it,
// and only declared fields reach the public site.
const focusKeywordKey = "_focus_keyword"

// FocusKeyword is the focus keyword in stored custom fields.
func FocusKeyword(stored json.RawMessage) string {
	values, err := model.ParseValues(stored)
	if err != nil {
		return ""
	}
	var keyword string
	if json.Unmarshal(values[focusKeywordKey], &keyword) != nil {
		return ""
	}
	return keyword
}

// withFocusKeyword is stored with keyword in it, or with none when it is empty.
func withFocusKeyword(stored json.RawMessage, keyword string) (json.RawMessage, error) {
	values, err := model.ParseValues(stored)
	if err != nil {
		return nil, fmt.Errorf("decode stored fields: %w", err)
	}
	delete(values, focusKeywordKey)
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		if values[focusKeywordKey], err = json.Marshal(keyword); err != nil {
			return nil, fmt.Errorf("encode focus keyword: %w", err)
		}
	}
	return values.JSON()
}

func checkFocusKeyword(keyword string) error {
	switch {
	case utf8.RuneCountInString(strings.TrimSpace(keyword)) > MaxFocusKeyword:
		return ValidationError{Msg: fmt.Sprintf("focus_keyword must be at most %d characters", MaxFocusKeyword), Field: "focus_keyword"}
	case !validText(keyword):
		return ValidationError{Msg: "focus_keyword must be valid text", Field: "focus_keyword"}
	}
	return nil
}

package notifications

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"gocms/api/internal/content"
	"gocms/api/internal/email"
	"gocms/api/internal/mailtexts"
)

const (
	maxDigestTitle = 150
	maxDigestAgent = 80
)

// digestMessage lists drafts, out of total, with links under adminURL.
func digestMessage(drafts []content.AgentDraft, total int, adminURL string) email.Message {
	adminURL = strings.TrimRight(adminURL, "/")
	summary, intro := "1 draft from an agent waits for review", "An agent left a draft that waits for review."
	if total != 1 {
		summary = fmt.Sprintf("%d drafts from agents wait for review", total)
		intro = fmt.Sprintf("Agents left %d drafts that wait for review.", total)
	}
	list := make([]string, 0, len(drafts)+1)
	for _, d := range drafts {
		title := plainLine(d.Title, maxDigestTitle)
		if title == "" {
			title = "Untitled"
		}
		list = append(list, fmt.Sprintf("%s\n%s, left by %s\n%s/entries/%s", title, plainLine(d.Type, maxDigestAgent), plainLine(d.Agent, maxDigestAgent), adminURL, d.ID))
	}
	if more := total - len(drafts); more > 0 {
		list = append(list, fmt.Sprintf("And %d more. All drafts:\n%s/entries?status=draft", more, adminURL))
	}
	m := mailtexts.DraftsDigest
	values := mailtexts.Values{
		"count": strconv.Itoa(total), "summary": summary, "intro": intro, "drafts": strings.Join(list, "\n\n"),
		"preferences_link": adminURL + "/notifications?view=preferences",
	}
	subject, text := m.BuiltIn(values)
	return email.Message{Subject: subject, Text: text, Key: m.Key, Values: values}
}

// ipv4 is an address without a name, which some mail programs link too.
var ipv4 = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)\.(\d+)`)

// plainLine makes text that someone else wrote safe to stand in a plain-text mail
// beside Sill's own links: one line of at most limit characters, without
// characters that show nothing or turn the text around, and without a web, mail
// or file address that a mail program would make a link. It puts a space inside
// such an address, so that a reader still sees what it says.
func plainLine(text string, limit int) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), unicode.In(r, unicode.Zl, unicode.Zp):
			return ' '
		case r == '\u200c', r == '\u200d': // Persian words and emoji need the joiners.
			return r
		case unicode.In(r, unicode.Cf, unicode.Co):
			return -1
		}
		return r
	}, text)
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) > limit {
		runes = append(runes[:limit-1], '…')
	}
	var b strings.Builder
	before := ' '
	for i, r := range runes {
		b.WriteRune(r)
		if i < len(runes)-1 && joinsAddress(before, r, runes[i+1]) {
			b.WriteByte(' ')
		}
		before = r
	}
	return ipv4.ReplaceAllString(b.String(), "$1. $2. $3. $4")
}

// joinsAddress reports whether r can hold the parts of an address together, as
// the dot of a domain does. The dots after "." are those that a browser or a
// person reads as one. A mark or a character that shows nothing after a dot is
// part of the address, which looks whole with it. A number such as 2.0 or a time
// such as 10:30 is no address.
func joinsAddress(before, r, after rune) bool {
	switch r {
	case '\\':
		return after == '\\'
	case '.', ':':
		if unicode.IsDigit(before) && unicode.IsDigit(after) {
			return false
		}
	case '@', '。', '．', '｡', '․', '﹒':
	default:
		return false
	}
	return before != ' ' && (unicode.In(after, unicode.L, unicode.Nd, unicode.M) || !unicode.IsGraphic(after) || strings.ContainsRune("/\\[-_", after))
}

// Package mailtexts holds the wording of every mail Sill sends: its name, its
// built-in subject and text, and the placeholders for what differs from one mail
// to the next. The mail workers, the preview, the test mail and the email
// settings all read it here. The texts that an administrator edited are in
// emailsettings, which checks and fills them in with this package.
package mailtexts

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxSubject and MaxText limit an edited text, in characters.
	MaxSubject = 150
	MaxText    = 5000
	// maxFilledSubject limits a subject with its values, which can be long names.
	maxFilledSubject = 250

	sampleAdmin = "https://admin.example.com"
)

// Group says whether a mail goes to an address where mail does not arrive or is
// not welcome.
type Group string

const (
	// Access is mail that people need to sign in or that is about the safety of
	// their account. It always goes out.
	Access Group = "access"
	// Notice is mail that nobody is locked out without. It is not sent to an
	// address that returned mail or whose owner marked a mail as spam.
	Notice Group = "notice"
)

// Mail is one kind of mail. Subject and Text are the built-in wording.
type Mail struct {
	Key, Name, Description string
	Group                  Group
	Subject, Text          string
	Placeholders           []Placeholder
}

// Placeholder stands in a text as its name in braces, such as {link}.
type Placeholder struct {
	Name, Description string
	// Sample is the made-up value of a preview or test. A link in it starts with
	// sampleAdmin.
	Sample string
	// Required keeps an edited text from leaving it out: without it the mail is
	// of no use to whoever gets it.
	Required bool
	// Link is an address in the admin that whoever gets the mail opens.
	Link bool
	// HasLinks marks a value with addresses in it. They need the room around them
	// that a Link needs.
	HasLinks bool
	// TextOnly keeps a value that can be long, empty or several lines out of the
	// subject.
	TextOnly bool
}

// Values are what the placeholders of one mail stand for, by name.
type Values map[string]string

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string           { return e.Msg }
func (e ValidationError) ValidationField() string { return e.Field }

var all []*Mail

func add(m Mail) *Mail {
	all = append(all, &m)
	return &m
}

// All lists every mail in display order.
func All() []*Mail { return all }

// Find returns the mail called key, or nil.
func Find(key string) *Mail {
	for _, m := range all {
		if m.Key == key {
			return m
		}
	}
	return nil
}

// Samples are made-up values for every placeholder, with links to adminURL.
func (m *Mail) Samples(adminURL string) Values {
	v := Values{}
	for _, p := range m.Placeholders {
		v[p.Name] = strings.ReplaceAll(p.Sample, sampleAdmin, strings.TrimRight(adminURL, "/"))
	}
	return v
}

var (
	// bracesRe also finds a brace that belongs to no placeholder, so that Check
	// can refuse a mistyped one.
	bracesRe = regexp.MustCompile(`\{[^{}\r\n]*\}|[{}]`)
	// ownLineRe finds a placeholder alone on its line but for spaces and tabs,
	// with the empty line after it.
	ownLineRe = regexp.MustCompile(`(?m)^[ \t]*\{[^{}\r\n]*\}[ \t]*(?:\n\n?|\z)`)
)

func nameOf(braces string) string { return strings.Trim(braces, "{}") }

func (m *Mail) placeholder(name string) (Placeholder, bool) {
	i := slices.IndexFunc(m.Placeholders, func(p Placeholder) bool { return p.Name == name })
	if i < 0 {
		return Placeholder{}, false
	}
	return m.Placeholders[i], true
}

// breaksLine reports whether r ends a line or is another control character.
func breaksLine(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
}

// Check returns a ValidationError that names what keeps subject and text from
// being sent as this mail.
func (m *Mail) Check(subject, text string) error {
	for _, f := range []struct {
		name, value string
		max         int
	}{{"subject", subject, MaxSubject}, {"text", text, MaxText}} {
		if strings.TrimSpace(f.value) == "" {
			return ValidationError{Msg: f.name + " must not be empty", Field: f.name}
		}
		if utf8.RuneCountInString(f.value) > f.max {
			return ValidationError{Msg: fmt.Sprintf("%s is too long: subject allows at most %d characters and text at most %d", f.name, MaxSubject, MaxText), Field: f.name}
		}
		if err := m.checkBraces(f.name, f.value); err != nil {
			return err
		}
	}
	if strings.ContainsFunc(subject, breaksLine) {
		return ValidationError{Msg: "subject must be one line without control characters", Field: "subject"}
	}
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return ValidationError{Msg: "text must not contain control characters other than line breaks and tabs", Field: "text"}
	}
	var missing []string
	for _, p := range m.Placeholders {
		if p.Required && !strings.Contains(text, "{"+p.Name+"}") {
			missing = append(missing, "{"+p.Name+"}")
		}
	}
	if len(missing) > 0 {
		return ValidationError{Msg: "text must contain " + strings.Join(missing, " and "), Field: "text"}
	}
	return nil
}

func (m *Mail) checkBraces(field, value string) error {
	for _, at := range bracesRe.FindAllStringIndex(value, -1) {
		found := value[at[0]:at[1]]
		if len(found) == 1 {
			return ValidationError{Msg: field + " has a " + found + " that belongs to no placeholder; braces are only for placeholders", Field: field}
		}
		p, ok := m.placeholder(nameOf(found))
		if !ok {
			names := make([]string, len(m.Placeholders))
			for i, p := range m.Placeholders {
				names[i] = "{" + p.Name + "}"
			}
			return ValidationError{Msg: fmt.Sprintf("%s has the unknown placeholder %s; this mail has %s", field, found, strings.Join(names, ", ")), Field: field}
		}
		if field == "subject" && (p.Link || p.TextOnly) {
			return ValidationError{Msg: "subject must not contain " + found + ", which is only for the text", Field: field}
		}
		// A mail program takes what touches a link for a part of its address.
		before, _ := utf8.DecodeLastRuneInString(value[:at[0]])
		after, _ := utf8.DecodeRuneInString(value[at[1]:])
		if (p.Link || p.HasLinks) && (at[0] > 0 && !unicode.IsSpace(before) || at[1] < len(value) && !unicode.IsSpace(after)) {
			return ValidationError{Msg: field + " needs a space or a line break before and after " + found + ", so that the link works", Field: field}
		}
	}
	return nil
}

// Fill puts values in the place of the placeholders of a subject and a text that
// Check accepts. A value is never searched for placeholders. A placeholder that
// stands alone on its line and has no value goes with the line and the empty one
// after it. Line breaks stay only in the values of a TextOnly placeholder.
func (m *Mail) Fill(subject, text string, values Values) (string, string) {
	value := func(braces string) string {
		name := nameOf(braces)
		if p, _ := m.placeholder(name); p.TextOnly {
			return values[name]
		}
		return oneLine(values[name])
	}
	text = ownLineRe.ReplaceAllStringFunc(text, func(line string) string {
		if value(bracesRe.FindString(line)) == "" {
			return ""
		}
		return line
	})
	filled := []rune(oneLine(bracesRe.ReplaceAllStringFunc(subject, value)))
	if len(filled) > maxFilledSubject {
		filled = append(filled[:maxFilledSubject-1], '…')
	}
	return string(filled), bracesRe.ReplaceAllStringFunc(text, value)
}

// BuiltIn fills in the built-in subject and text.
func (m *Mail) BuiltIn(values Values) (subject, text string) {
	return m.Fill(m.Subject, m.Text, values)
}

func oneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if breaksLine(r) {
			return ' '
		}
		return r
	}, strings.ReplaceAll(text, "\r\n", "\n"))
}

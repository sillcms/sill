package mailtexts

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestEveryBuiltInTextIsOneThatCouldBeSaved(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range All() {
		if m.Key == "" || m.Name == "" || m.Description == "" || seen[m.Key] {
			t.Errorf("%q: incomplete, or a second mail with this key", m.Key)
		}
		seen[m.Key] = true
		if err := m.Check(m.Subject, m.Text); err != nil {
			t.Errorf("%s: %v", m.Key, err)
		}
		samples := m.Samples("https://admin.example.test/")
		for _, p := range m.Placeholders {
			if p.Description == "" || samples[p.Name] == "" {
				t.Errorf("%s: {%s} lacks a description or a sample", m.Key, p.Name)
			}
			if p.Link && !strings.HasPrefix(samples[p.Name], "https://admin.example.test/") {
				t.Errorf("%s: the sample of {%s} is %q, want a page of the admin", m.Key, p.Name, samples[p.Name])
			}
		}
	}
}

func TestCheckNamesWhatIsWrong(t *testing.T) {
	const ok = "Go to {link} now."
	for _, tc := range []struct{ name, subject, text, field, want string }{
		{"no link", "Reset", "Go away", "text", "text must contain {link}"},
		{"link only in the subject", "{link}", ok, "subject", "{link}, which is only for the text"},
		{"several lines in the subject", "{note}", ok, "subject", "{note}, which is only for the text"},
		{"unknown name", "Hi {name}", ok, "subject", "unknown placeholder {name}; this mail has {link}, {inviter}, {role}, {note}, {expires}"},
		{"wrong case", "Hi", ok + " {Link}", "text", "unknown placeholder {Link}"},
		{"spaces", "Hi", ok + " { link }", "text", "unknown placeholder { link }"},
		{"half a placeholder", "Hi", ok + " {role", "text", "text has a { that belongs to no placeholder"},
		{"two braces", "Hi", "Go to {{link}}", "text", "text has a { that belongs to no placeholder"},
		{"template language", "Hi", ok + " {{.Token}}", "text", "text has a { that belongs to no placeholder"},
		{"text on the link", "Hi", "Go to {link}/x", "text", "space or a line break before and after {link}"},
		{"full stop on the link", "Hi", "Go to {link}.", "text", "space or a line break before and after {link}"},
		{"two placeholders in one", "Hi", "Go to {link}{role}", "text", "space or a line break before and after {link}"},
		{"no subject", " ", ok, "subject", "subject must not be empty"},
		{"no text", "Hi", "\n", "text", "text must not be empty"},
		{"two lines", "Hi\r\nBcc: eve@example.com", ok, "subject", "one line"},
		{"Unicode line break", "Hi\u2028there", ok, "subject", "one line"},
		{"control character", "Hi", ok + "\x00", "text", "control characters"},
		{"long subject", strings.Repeat("é", 151), ok, "subject", "subject allows at most 150 characters and text at most 5000"},
		{"long text", "Hi", ok + strings.Repeat("é", 5000), "text", "subject allows at most 150 characters and text at most 5000"},
	} {
		err := Invite.Check(tc.subject, tc.text)
		var ve ValidationError
		if !errors.As(err, &ve) || ve.Field != tc.field || !strings.Contains(ve.Msg, tc.want) {
			t.Errorf("%s: %v on %q, want %q on %s", tc.name, err, ve.Field, tc.want, tc.field)
		}
	}
	for _, text := range []string{ok, "{link}", "{note}\n{link}\tand {role}{expires}"} {
		if err := Invite.Check(strings.Repeat("é", 150), text); err != nil {
			t.Errorf("Check(%q) = %v", text, err)
		}
	}
	if err := (&Mail{Placeholders: []Placeholder{{Name: "a", Required: true}, {Name: "b", Required: true}}}).Check("Hi", "Hi"); err == nil || !strings.Contains(err.Error(), "{a} and {b}") {
		t.Errorf("two missing placeholders = %v, want both named", err)
	}
}

func TestAPlaceholderWithLinksNeedsSpaceAroundIt(t *testing.T) {
	for _, text := range []string{"{drafts}.\n\n{preferences_link}", "See{drafts}\n\n{preferences_link}"} {
		if err := DraftsDigest.Check("{summary}", text); err == nil || !strings.Contains(err.Error(), "before and after {drafts}") {
			t.Errorf("Check(%q) = %v, want a refusal that names {drafts}", text, err)
		}
	}
	if err := DraftsDigest.Check(DraftsDigest.Subject, DraftsDigest.Text); err != nil {
		t.Errorf("the built-in digest text = %v", err)
	}
}

func TestFillReplacesEachPlaceholderOnce(t *testing.T) {
	values := Values{"link": "https://admin.example.test/x", "inviter": "{link}\r\nBcc: eve@example.com", "role": "{role} $1 %s", "note": "{link}\n\nTwo {{lines}}", "expires": ""}
	subject, text := Invite.Fill("{inviter} asks", "{inviter} as {role}\n\n{note}\n\n{expires}\n\nGo to {link}", values)
	if want := "{link} Bcc: eve@example.com asks"; subject != want {
		t.Errorf("subject = %q, want %q", subject, want)
	}
	if want := "{link} Bcc: eve@example.com as {role} $1 %s\n\n{link}\n\nTwo {{lines}}\n\nGo to https://admin.example.test/x"; text != want {
		t.Errorf("text = %q, want %q", text, want)
	}
	values["note"] = ""
	if _, text = Invite.Fill("Hi", "One\n\n{note}\n\nTwo {note}, three\n{note}\nfour", values); text != "One\n\nTwo , three\nfour" {
		t.Errorf("without a note: %q", text)
	}
	if _, text = Invite.Fill("Hi", "One\n\n  \t{note}  \n\nTwo", values); text != "One\n\nTwo" {
		t.Errorf("without a note on a whitespace-only line: %q", text)
	}
	if _, text = Invite.Fill("Hi", "One\n  {note}", values); text != "One\n" {
		t.Errorf("without a note on the last line: %q", text)
	}
	values["inviter"] = strings.Repeat("信", 400)
	if subject, _ = Invite.Fill("{inviter}", "Hi", values); len([]rune(subject)) != maxFilledSubject || !strings.HasSuffix(subject, "…") {
		t.Errorf("a long value makes a subject of %d characters", len([]rune(subject)))
	}
}

// A mail without a group would go to a marked address, or lock somebody out. Which
// one it is has to be decided for each new mail, so the lists are written out here.
func TestEveryMailIsInAGroup(t *testing.T) {
	want := map[Group][]string{
		Access: {"password_reset", "invite", "email_change", "email_change_notice", "two_factor_reminder", "two_factor_reset", "oidc_account_connected", "oidc_account_disconnected",
			"sign_in.suspicious", "sign_in.after_failures"},
		Notice: {"token.expiring", "invite.renewal_requested", "drafts.digest"},
	}
	got := map[Group][]string{}
	for _, m := range All() {
		if m.Group != Access && m.Group != Notice {
			t.Errorf("mail %s has the group %q: say whether it goes to an address that returned mail, with Access or Notice", m.Key, m.Group)
		}
		got[m.Group] = append(got[m.Group], m.Key)
	}
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("mails by group = %v, want %v", got, want)
	}
}

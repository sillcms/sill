package email

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gocms/api/internal/logging"
)

// Provider is a mail provider that reports returned mail to a webhook.
type Provider struct{ Key, Name string }

var (
	Resend  = Provider{Key: "resend", Name: "Resend"}
	Mailgun = Provider{Key: "mailgun", Name: "Mailgun"}
	// Providers are in display order.
	Providers = []Provider{Resend, Mailgun}
)

// The kinds of a Report.
const (
	ReportReturned = "returned"
	ReportSpam     = "spam"
)

// Report is what a provider says about one mail. Kind is empty for news that
// changes nothing, such as a delay; the other fields then are too.
type Report struct {
	// ID is the provider's own for the report, the same each time it is sent.
	ID        string
	Kind      string
	Recipient string
	// MessageID is the mail's Message-ID header without its angle brackets.
	MessageID string
	// ByRecipient means that the provider may have given the mail a Message-ID of
	// its own, so a mail with another one can still be the mail.
	ByRecipient bool
	// Reason is one line of plain text, without links or codes from the mail.
	Reason string
}

var (
	// ErrReportRefused is the same for a missing, a wrong and an old signature.
	ErrReportRefused = errors.New("the report is not signed as it should be")
	// ErrReportUnreadable is a signed report in another form than the provider documents.
	ErrReportUnreadable = errors.New("the report could not be read")
)

const (
	// reportMaxAge is how far a report's signed time may be from now.
	reportMaxAge     = 5 * time.Minute
	maxReportID      = 200
	maxReportReason  = 300
	resendSecretMark = "whsec_"
)

// ResendKey decodes the signing secret of a Resend webhook. It refuses a short
// one, because anybody can sign with an empty key.
func ResendKey(secret logging.Secret) ([]byte, error) {
	encoded, ok := strings.CutPrefix(string(secret), resendSecretMark)
	key, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil || len(key) < 16 {
		return nil, errors.New("must be the signing secret of the webhook, which starts with " + resendSecretMark)
	}
	return key, nil
}

// ReadReport checks the signature of a webhook request from p and only then reads
// what it says. header returns a request header, or "". It returns
// ErrReportRefused or ErrReportUnreadable for a request that holds no report.
func ReadReport(p Provider, secret logging.Secret, header func(string) string, body []byte, now time.Time) (Report, error) {
	read := readMailgun
	if p == Resend {
		read = readResend
	}
	r, err := read(secret, header, body, now)
	if err != nil || r.Kind == "" {
		return Report{}, err
	}
	r.ID, r.Recipient = plainLine(r.ID), plainLine(r.Recipient)
	r.MessageID = strings.Trim(plainLine(r.MessageID), "<>")
	r.Reason = reportReason(r.Reason)
	if r.ID == "" || len(r.ID) > maxReportID || r.Recipient == "" || r.MessageID == "" && !r.ByRecipient {
		return Report{}, ErrReportUnreadable
	}
	return r, nil
}

// readResend reads a report in the form of https://resend.com/docs/webhooks. The
// signature is over the id, the time and the raw body.
func readResend(secret logging.Secret, header func(string) string, body []byte, now time.Time) (Report, error) {
	key, err := ResendKey(secret)
	if err != nil {
		return Report{}, ErrReportRefused
	}
	id, at := header("svix-id"), header("svix-timestamp")
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%s.%s.", id, at) // a hash never returns an error
	_, _ = mac.Write(body)
	want := mac.Sum(nil)
	signed := false
	// While a secret is being changed, the header has one signature for each.
	for _, signature := range strings.Fields(header("svix-signature")) {
		version, encoded, _ := strings.Cut(signature, ",")
		got, err := base64.StdEncoding.DecodeString(encoded)
		if version == "v1" && err == nil && hmac.Equal(got, want) {
			signed = true
		}
	}
	if !signed || !recent(at, now) {
		return Report{}, ErrReportRefused
	}
	var in struct {
		Type string `json:"type"`
		Data struct {
			MessageID string   `json:"message_id"`
			To        []string `json:"to"`
			Bounce    struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"bounce"`
			Suppressed struct {
				Message string `json:"message"`
			} `json:"suppressed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return Report{}, ErrReportUnreadable
	}
	r := Report{ID: id, MessageID: in.Data.MessageID, ByRecipient: true}
	switch {
	case in.Type == "email.bounced" && in.Data.Bounce.Type == "Permanent":
		r.Kind, r.Reason = ReportReturned, in.Data.Bounce.Message
	case in.Type == "email.suppressed":
		// Resend did not even try, because an earlier mail to the address came back.
		r.Kind, r.Reason = ReportReturned, in.Data.Suppressed.Message
	case in.Type == "email.complained":
		r.Kind = ReportSpam
	default:
		return Report{}, nil
	}
	// Every mail of Sill has one recipient.
	if len(in.Data.To) != 1 {
		return Report{}, nil
	}
	r.Recipient = in.Data.To[0]
	return r, nil
}

// readMailgun reads a report in the form of
// https://documentation.mailgun.com/docs/mailgun/user-manual/webhooks. The
// signature is over a time and a random token and leaves out the report itself,
// and one key signs for the whole account. So the report has to name a Message-ID,
// which Mailgun takes over from the mail and nobody can guess.
func readMailgun(secret logging.Secret, _ func(string) string, body []byte, now time.Time) (Report, error) {
	var signed struct {
		Signature struct {
			Timestamp json.Number `json:"timestamp"`
			Token     string      `json:"token"`
			Signature string      `json:"signature"`
		} `json:"signature"`
		Event json.RawMessage `json:"event-data"`
	}
	if err := json.Unmarshal(body, &signed); err != nil || secret == "" {
		return Report{}, ErrReportRefused
	}
	s := signed.Signature
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(s.Timestamp.String() + s.Token))
	got, err := hex.DecodeString(s.Signature)
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) || !recent(s.Timestamp.String(), now) {
		return Report{}, ErrReportRefused
	}
	var in struct {
		ID        string `json:"id"`
		Event     string `json:"event"`
		Severity  string `json:"severity"`
		Reason    string `json:"reason"`
		Recipient string `json:"recipient"`
		Status    struct {
			Message     string `json:"message"`
			Description string `json:"description"`
		} `json:"delivery-status"`
		Message struct {
			Headers struct {
				MessageID string `json:"message-id"`
			} `json:"headers"`
		} `json:"message"`
	}
	if err := json.Unmarshal(signed.Event, &in); err != nil {
		return Report{}, ErrReportUnreadable
	}
	r := Report{ID: in.ID, Recipient: in.Recipient, MessageID: in.Message.Headers.MessageID}
	switch {
	case in.Event == "failed" && in.Severity == "permanent":
		r.Kind = ReportReturned
		for _, text := range []string{in.Status.Message, in.Status.Description, in.Reason} {
			if r.Reason = text; strings.TrimSpace(text) != "" {
				break
			}
		}
	case in.Event == "complained":
		r.Kind = ReportSpam
	default:
		return Report{}, nil
	}
	return r, nil
}

// recent reports whether timestamp, in seconds since 1970, is close to now.
func recent(timestamp string, now time.Time) bool {
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	return err == nil && now.Sub(time.Unix(seconds, 0)).Abs() <= reportMaxAge
}

// plainLine makes one line of text from outside, without characters that show
// nothing or turn the text around.
func plainLine(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), unicode.In(r, unicode.Zl, unicode.Zp):
			return ' '
		case unicode.In(r, unicode.Cf, unicode.Co):
			return -1
		}
		return r
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

// A server can quote the mail that it returns, and with it a link to set a
// password. Sill's codes are 64 hexadecimal digits; a line break in the quote can
// leave a part of one.
var (
	quotedLink = regexp.MustCompile(`(?i)\S*(?:://|token=)\S*`)
	quotedCode = regexp.MustCompile(`(?i)[0-9a-f]{16,}`)
)

// reportReason is what a provider gives as the reason, fit to be stored and shown.
func reportReason(text string) string {
	text = quotedLink.ReplaceAllString(plainLine(text), "[link]")
	text = quotedCode.ReplaceAllString(text, "[code]")
	if runes := []rune(text); len(runes) > maxReportReason {
		text = string(runes[:maxReportReason-1]) + "…"
	}
	return text
}

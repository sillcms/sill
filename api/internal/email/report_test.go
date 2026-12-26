package email

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/logging"
)

// The signed example of https://resend.com/docs/webhooks/verify-webhooks-requests
// with the secret that Svix documents for it.
const (
	exampleSecret    = logging.Secret("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw")
	exampleID        = "msg_p5jXN8AQM9LWM0D4loKWxJek"
	exampleTime      = 1614265330
	exampleSignature = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
	exampleBody      = `{"test": 2432232314}`
)

func resendHeaders(id, at, signature string) func(string) string {
	return func(name string) string {
		return map[string]string{"svix-id": id, "svix-timestamp": at, "svix-signature": signature}[name]
	}
}

func TestResendsDocumentedSignatureIsAccepted(t *testing.T) {
	at := strconv.Itoa(exampleTime)
	now := time.Unix(exampleTime, 0)
	other := "v1," + base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct {
		name                string
		secret              logging.Secret
		id, time, signature string
		body                string
		now                 time.Time
		want                error
	}{
		{"as documented", exampleSecret, exampleID, at, exampleSignature, exampleBody, now, nil},
		{"next to another signature", exampleSecret, exampleID, at, other + " " + exampleSignature, exampleBody, now, nil},
		{"after five minutes", exampleSecret, exampleID, at, exampleSignature, exampleBody, now.Add(5 * time.Minute), nil},
		{"older than five minutes", exampleSecret, exampleID, at, exampleSignature, exampleBody, now.Add(5*time.Minute + time.Second), ErrReportRefused},
		{"from the future", exampleSecret, exampleID, at, exampleSignature, exampleBody, now.Add(-5*time.Minute - time.Second), ErrReportRefused},
		{"another body", exampleSecret, exampleID, at, exampleSignature, `{"test": 2432232315}`, now, ErrReportRefused},
		{"another id", exampleSecret, "msg_other", at, exampleSignature, exampleBody, now, ErrReportRefused},
		{"another time", exampleSecret, exampleID, strconv.Itoa(exampleTime + 1), exampleSignature, exampleBody, now, ErrReportRefused},
		{"another version", exampleSecret, exampleID, at, "v1a," + strings.TrimPrefix(exampleSignature, "v1,"), exampleBody, now, ErrReportRefused},
		{"a wrong signature", exampleSecret, exampleID, at, other, exampleBody, now, ErrReportRefused},
		{"no signature", exampleSecret, exampleID, at, "", exampleBody, now, ErrReportRefused},
		{"no headers", exampleSecret, "", "", "", exampleBody, now, ErrReportRefused},
		{"another secret", "whsec_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", exampleID, at, exampleSignature, exampleBody, now, ErrReportRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReadReport(Resend, tc.secret, resendHeaders(tc.id, tc.time, tc.signature), []byte(tc.body), tc.now); !errors.Is(err, tc.want) {
				t.Errorf("ReadReport = %v, want %v", err, tc.want)
			}
		})
	}
}

// Anybody can sign with an empty key.
func TestAnEmptySecretSignsNothing(t *testing.T) {
	at := strconv.Itoa(exampleTime)
	now := time.Unix(exampleTime, 0)
	mac := hmac.New(sha256.New, nil)
	mac.Write([]byte(exampleID + "." + at + "." + exampleBody))
	headers := resendHeaders(exampleID, at, "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	for _, secret := range []logging.Secret{"", "whsec_"} {
		if _, err := ReadReport(Resend, secret, headers, []byte(exampleBody), now); !errors.Is(err, ErrReportRefused) {
			t.Errorf("Resend with the secret %q = %v, want ErrReportRefused", string(secret), err)
		}
	}
	mac = hmac.New(sha256.New, nil)
	mac.Write([]byte(at + "token"))
	body := fmt.Sprintf(`{"signature":{"timestamp":%q,"token":"token","signature":%q},"event-data":{}}`, at, hex.EncodeToString(mac.Sum(nil)))
	if _, err := ReadReport(Mailgun, "", nil, []byte(body), now); !errors.Is(err, ErrReportRefused) {
		t.Errorf("Mailgun without a key = %v, want ErrReportRefused", err)
	}
}

// signResend signs body with exampleSecret at exampleTime.
func signResend(t *testing.T, body string) (Report, error) {
	t.Helper()
	key, err := ResendKey(exampleSecret)
	if err != nil {
		t.Fatal(err)
	}
	at := strconv.Itoa(exampleTime)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("msg_1." + at + "." + body))
	return ReadReport(Resend, exampleSecret, resendHeaders("msg_1", at, "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil))), []byte(body), time.Unix(exampleTime, 0))
}

// The payloads are those of https://resend.com/docs/webhooks/emails.
func TestReadsTheReportsOfResend(t *testing.T) {
	event := func(kind, details string) string {
		return `{"type":"` + kind + `","created_at":"2026-11-22T23:41:12.126Z","data":{"created_at":"2026-11-22T23:41:11.894Z",
			"email_id":"56761188-7520-42d8-8898-ff6fc54ce618","message_id":"<111-222-333@email.example.com>",
			"from":"Acme <onboarding@resend.dev>","to":["delivered@resend.dev"],"subject":"Sending this example"` + details + `}}`
	}
	returned := Report{ID: "msg_1", Kind: ReportReturned, Recipient: "delivered@resend.dev", MessageID: "111-222-333@email.example.com", ByRecipient: true}
	bounced, suppressed, spam := returned, returned, returned
	bounced.Reason = "The recipient's email address is on the suppression list."
	suppressed.Reason = "Resend has suppressed sending to this address"
	spam.Kind = ReportSpam
	for _, tc := range []struct {
		name, body string
		want       Report
	}{
		{"a permanent bounce", event("email.bounced", `,"bounce":{"message":"The recipient's email address is on the suppression list.","subType":"Suppressed","type":"Permanent"}`), bounced},
		{"a temporary bounce", event("email.bounced", `,"bounce":{"message":"Mailbox full","subType":"MailboxFull","type":"Temporary"}`), Report{}},
		{"a bounce without a type", event("email.bounced", `,"bounce":{"message":"Unknown"}`), Report{}},
		{"a suppressed address", event("email.suppressed", `,"suppressed":{"message":"Resend has suppressed sending to this address","type":"OnAccountSuppressionList"}`), suppressed},
		{"a complaint", event("email.complained", ""), spam},
		{"a delay", event("email.delivery_delayed", ""), Report{}},
		{"a delivery", event("email.delivered", ""), Report{}},
		{"a mail to two people", strings.Replace(event("email.complained", ""), `"delivered@resend.dev"`, `"a@example.com","b@example.com"`, 1), Report{}},
	} {
		if got, err := signResend(t, tc.body); err != nil || got != tc.want {
			t.Errorf("%s = %+v, %v, want %+v", tc.name, got, err, tc.want)
		}
	}
	for _, body := range []string{`{`, `{"type":"email.complained","data":{"to":[""]}}`, `{"type":"email.complained","data":{"to":"a@example.com"}}`} {
		if _, err := signResend(t, body); !errors.Is(err, ErrReportUnreadable) {
			t.Errorf("a signed %s = %v, want ErrReportUnreadable", body, err)
		}
	}
}

// The signature is the HMAC-SHA256 of the time and token in Mailgun's documentation
// with this key, computed with another program.
const (
	mailgunKey       = logging.Secret("mailgun-signing-key-of-a-test")
	mailgunTime      = 1770920772
	mailgunToken     = "e0b5477167110d68991efc6b9f89f0a11066af27834600e123"
	mailgunSignature = "672a08cdfdf5419621b9aa30fa399ec2430a0f0a579837791bb776667ef78988"
)

func mailgunBody(at, token, signature, event string) string {
	return `{"signature":{"timestamp":` + at + `,"token":"` + token + `","signature":"` + signature + `"},"event-data":` + event + `}`
}

// The event is the permanent failure of
// https://github.com/mailgun/documentation/blob/master/source/api-events.rst.
const mailgunFailed = `{"event":"failed","id":"pl271FzxTTmGRW8Uj3dUWw","timestamp":1529701969.818328,"severity":"permanent","reason":"suppress-bounce",
	"delivery-status":{"attempt-no":1,"message":"","code":605,"description":"Not delivering to previously bounced address"},
	"message":{"headers":{"to":"joan@example.com","message-id":"20180622211249.1.2A6098970A380E12@example.org","subject":"Test Subject"}},
	"recipient":"joan@example.com","user-variables":{}}`

func TestReadsTheReportsOfMailgun(t *testing.T) {
	now := time.Unix(mailgunTime, 0)
	read := func(event string) (Report, error) {
		return ReadReport(Mailgun, mailgunKey, nil, []byte(mailgunBody(`"1770920772"`, mailgunToken, mailgunSignature, event)), now)
	}
	returned := Report{ID: "pl271FzxTTmGRW8Uj3dUWw", Kind: ReportReturned, Recipient: "joan@example.com", MessageID: "20180622211249.1.2A6098970A380E12@example.org", Reason: "Not delivering to previously bounced address"}
	answered, spam := returned, returned
	answered.Reason = "550 5.1.1 No such user"
	spam.Kind, spam.Reason = ReportSpam, ""
	for _, tc := range []struct {
		name, event string
		want        Report
	}{
		{"a permanent failure", mailgunFailed, returned},
		{"a permanent failure with an answer", strings.Replace(mailgunFailed, `"message":""`, `"message":"550 5.1.1 No such user"`, 1), answered},
		{"a temporary failure", strings.Replace(mailgunFailed, "permanent", "temporary", 1), Report{}},
		{"a complaint", `{"event":"complained","id":"pl271FzxTTmGRW8Uj3dUWw","message":{"headers":{"message-id":"20180622211249.1.2A6098970A380E12@example.org"}},"recipient":"joan@example.com"}`, spam},
		{"a delivery", strings.Replace(mailgunFailed, `"failed"`, `"delivered"`, 1), Report{}},
	} {
		if got, err := read(tc.event); err != nil || got != tc.want {
			t.Errorf("%s = %+v, %v, want %+v", tc.name, got, err, tc.want)
		}
	}
	// The signature leaves out the event, so without the id of a mail it proves too little.
	for name, event := range map[string]string{
		"no message id": strings.Replace(mailgunFailed, "message-id", "other", 1),
		"no id":         strings.Replace(mailgunFailed, "pl271FzxTTmGRW8Uj3dUWw", "", 1),
		"a huge id":     strings.Replace(mailgunFailed, "pl271FzxTTmGRW8Uj3dUWw", strings.Repeat("x", 201), 1),
	} {
		if _, err := read(event); !errors.Is(err, ErrReportUnreadable) {
			t.Errorf("%s = %v, want ErrReportUnreadable", name, err)
		}
	}
	for _, tc := range []struct {
		name, body string
		now        time.Time
		want       error
	}{
		{"the time as a number", mailgunBody("1770920772", mailgunToken, mailgunSignature, mailgunFailed), now, nil},
		{"older than five minutes", mailgunBody(`"1770920772"`, mailgunToken, mailgunSignature, mailgunFailed), now.Add(5*time.Minute + time.Second), ErrReportRefused},
		{"another time", mailgunBody(`"1770920773"`, mailgunToken, mailgunSignature, mailgunFailed), now, ErrReportRefused},
		{"another token", mailgunBody(`"1770920772"`, "other", mailgunSignature, mailgunFailed), now, ErrReportRefused},
		{"a wrong signature", mailgunBody(`"1770920772"`, mailgunToken, strings.Repeat("0", 64), mailgunFailed), now, ErrReportRefused},
		{"an empty signature", mailgunBody(`"1770920772"`, mailgunToken, "", mailgunFailed), now, ErrReportRefused},
		{"no signature", `{"event-data":` + mailgunFailed + `}`, now, ErrReportRefused},
		{"no JSON", `event=failed`, now, ErrReportRefused},
		{"nothing", ``, now, ErrReportRefused},
	} {
		if _, err := ReadReport(Mailgun, mailgunKey, nil, []byte(tc.body), tc.now); !errors.Is(err, tc.want) {
			t.Errorf("%s = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestAReasonIsOneShortLineWithoutTheMailInIt(t *testing.T) {
	code := strings.Repeat("0f", 32)
	for in, want := range map[string]string{
		"550 5.1.1 No such user":                                       "550 5.1.1 No such user",
		"550\r\n\tNo\x00 such\u2028user\x1b[31m":                       "550 No such user [31m",
		"evil\u202egnp.exe\u200b":                                      "evilgnp.exe",
		"<script>alert(1)</script>":                                    "<script>alert(1)</script>",
		"Spam: https://admin.example/reset#token=" + code + " in body": "Spam: [link] in body",
		"Spam: ht\u200btps://admin.example/x in body":                  "Spam: [link] in body",
		"Quoted token=" + code:                                         "Quoted [link]",
		"Quoted " + code[:40] + "=\r\n" + code[40:] + " end":           "Quoted [code]= [code] end",
		"": "",
	} {
		if got := reportReason(in); got != want {
			t.Errorf("reportReason(%q) = %q, want %q", in, got, want)
		}
	}
	if got := []rune(reportReason(strings.Repeat("é ", 5000))); len(got) != maxReportReason || got[len(got)-1] != '…' {
		t.Errorf("a long reason keeps %d characters, want %d", len(got), maxReportReason)
	}
}

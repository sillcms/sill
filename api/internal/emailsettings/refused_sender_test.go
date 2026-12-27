package emailsettings

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/email"
	"gocms/api/internal/testdb"
)

// mailServer is an SMTP server that takes any number of mails. It answers MAIL
// FROM and RCPT TO with what refuse holds for the address, and accepts the rest.
// With an entry for ".", it hangs up when it has the message.
type mailServer struct {
	mu     sync.Mutex
	refuse map[string]string
	asked  []string // the sender of each session
	took   []string // sender, recipient and headers of each accepted mail
}

func startMailServer(t *testing.T) (*mailServer, *email.SMTP) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s := &mailServer{refuse: map[string]string{}}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.session(conn)
		}
	}()
	return s, &email.SMTP{Addr: ln.Addr().String(), From: testConfig.From}
}

func (s *mailServer) session(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	write := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	write("220 fake ready")
	var mail []string
	inData := false
	for lines := bufio.NewScanner(conn); lines.Scan(); {
		line := lines.Text()
		_, address, _ := strings.Cut(strings.TrimSuffix(line, ">"), ":<")
		s.mu.Lock()
		answer, hangUp := s.refuse[address], s.refuse["."] != ""
		if strings.HasPrefix(line, "MAIL FROM") {
			s.asked = append(s.asked, address)
		}
		if inData && line == "." {
			s.took = append(s.took, strings.Join(mail, "\n"))
		}
		s.mu.Unlock()
		switch {
		case inData && line == "." && hangUp:
			return
		case inData && line == ".":
			inData = false
			write("250 queued")
		case inData:
			mail = append(mail, line)
		case line == "DATA":
			inData = true
			write("354 go ahead")
		case address != "" && answer != "":
			write(answer)
		default:
			if address != "" {
				mail = append(mail, line)
			}
			write("250 ok")
		}
	}
}

func (s *mailServer) refuses(address, answer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse[address] = answer
}

// next returns the senders tried and the mails taken since the last call.
func (s *mailServer) next() (asked, took []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	asked, took, s.asked, s.took = s.asked, s.took, nil, nil
	return asked, took
}

func newRefusalTest(t *testing.T) (*Store, *mailServer, *pgxpool.Pool) {
	t.Helper()
	pool := testdb.Open(t)
	server, driver := startMailServer(t)
	s := NewStore(pool, testConfig, driver)
	if _, err := s.Put(t.Context(), Settings{SenderName: "News", SenderAddress: "news@example.com", ReplyTo: "help@example.com"}, nil); err != nil {
		t.Fatal(err)
	}
	return s, server, pool
}

var resetMail = email.Message{To: "ana@example.com", Subject: "Reset", Text: "https://admin.example.com/reset#token=s3cret"}

func refusal(t *testing.T, s *Store) *SenderRefusal {
	t.Helper()
	o, err := s.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return o.SenderRefusal
}

func TestARefusedSenderIsReplacedByMailFrom(t *testing.T) {
	s, server, _ := newRefusalTest(t)
	const answer = "553 5.7.1 <news@example.com>: Sender address rejected: not owned by user"
	server.refuses("news@example.com", answer)
	if err := s.Send(t.Context(), resetMail); err != nil {
		t.Fatalf("Send = %v, want it sent from MAIL_FROM", err)
	}
	asked, took := server.next()
	if strings.Join(asked, " ") != "news@example.com noreply@env.example" || len(took) != 1 {
		t.Fatalf("tried %v and got %d mails through, want the saved sender, then MAIL_FROM", asked, len(took))
	}
	for _, want := range []string{"MAIL FROM:<noreply@env.example", "RCPT TO:<ana@example.com", `From: "Sill" <noreply@env.example>`, "Reply-To: help@example.com"} {
		if !strings.Contains(took[0], want) {
			t.Errorf("the mail lacks %q:\n%s", want, took[0])
		}
	}
	if r := refusal(t, s); r == nil || r.Code != 553 || time.Since(r.RefusedAt).Abs() > time.Minute {
		t.Errorf("refusal = %+v, want code 553 a moment ago", r)
	}

	// Other settings do not change what the server thinks of the address.
	o, err := s.Put(t.Context(), Settings{SenderAddress: "news@example.com"}, nil)
	if err != nil || o.SenderRefusal == nil {
		t.Errorf("a save of the same address ended the refusal: %+v, %v", o, err)
	}
	server.refuses("news@example.com", "")
	if err := s.Send(t.Context(), resetMail); err != nil {
		t.Fatal(err)
	}
	if asked, _ := server.next(); strings.Join(asked, " ") != "news@example.com" {
		t.Errorf("tried %v after the server came round, want the saved sender only", asked)
	}
	if r := refusal(t, s); r != nil {
		t.Errorf("refusal = %+v after a mail from the saved sender, want none", r)
	}
}

func TestAnotherSenderEndsTheRefusal(t *testing.T) {
	s, server, _ := newRefusalTest(t)
	server.refuses("news@example.com", "550 no")
	if err := s.Send(t.Context(), resetMail); err != nil {
		t.Fatal(err)
	}
	if refusal(t, s) == nil {
		t.Fatal("no refusal to end")
	}
	for _, address := range []string{"other@example.com", "news@example.com"} {
		if o, err := s.Put(t.Context(), Settings{SenderAddress: address}, nil); err != nil || o.SenderRefusal != nil {
			t.Errorf("after saving %s: refusal %+v, %v, want none", address, o.SenderRefusal, err)
		}
	}
}

func TestOnlyARefusedSenderIsTriedAgain(t *testing.T) {
	s, server, _ := newRefusalTest(t)
	for _, tc := range []struct{ name, address, answer string }{
		{"recipient", "ana@example.com", "550 5.1.1 <ana@example.com>: Recipient address rejected: User unknown"},
		{"sign-in", "news@example.com", "530 5.7.0 Authentication required"},
		{"connection", "news@example.com", "550 5.7.1 Client host [192.0.2.1] blocked"},
		{"later", "news@example.com", "451 4.3.0 Try again later"},
		{"no answer to the message", ".", "hang up"},
	} {
		server.refuses(tc.address, tc.answer)
		if err := s.Send(t.Context(), resetMail); err == nil {
			t.Errorf("%s: Send succeeded, want the refusal", tc.name)
		}
		if asked, _ := server.next(); len(asked) != 1 {
			t.Errorf("%s: tried %v, want the saved sender only", tc.name, asked)
		}
		if r := refusal(t, s); r != nil {
			t.Errorf("%s: counts as a refused sender: %+v", tc.name, r)
		}
		server.refuses(tc.address, "")
	}

	// With MAIL_FROM saved as the sender there is nothing else to try.
	if _, err := s.Put(t.Context(), Settings{SenderName: "News", SenderAddress: "NoReply@env.example"}, nil); err != nil {
		t.Fatal(err)
	}
	server.refuses("NoReply@env.example", "553 not yours")
	if err := s.Send(t.Context(), resetMail); err == nil {
		t.Error("MAIL_FROM refused: Send succeeded, want the refusal")
	}
	if asked, _ := server.next(); len(asked) != 1 {
		t.Errorf("MAIL_FROM refused: tried %v, want one try", asked)
	}
}

func TestATestMailIsNeverSentFromMailFrom(t *testing.T) {
	s, server, _ := newRefusalTest(t)
	server.refuses("news@example.com", "553 5.7.1 <news@example.com>: Sender address rejected: not owned by user")
	r, err := s.SendTest(t.Context(), "invite", "me@example.com")
	if err != nil || r.Sent || r.Reason != "The mail server refused the sender address (553)" {
		t.Errorf("SendTest = %+v, %v, want the refusal", r, err)
	}
	if asked, _ := server.next(); len(asked) != 1 {
		t.Errorf("the test tried %v, want the saved sender only", asked)
	}

	// A test that arrives shows that the sender works again.
	if err := s.Send(t.Context(), resetMail); err != nil || refusal(t, s) == nil {
		t.Fatalf("Send = %v, want a refusal to end", err)
	}
	server.refuses("news@example.com", "")
	if r, err := s.SendTest(t.Context(), "invite", "me@example.com"); err != nil || !r.Sent {
		t.Fatalf("SendTest = %+v, %v", r, err)
	}
	if r := refusal(t, s); r != nil {
		t.Errorf("refusal = %+v after a test from the saved sender, want none", r)
	}
}

// A second try that is cut off may have been delivered, and the job then sends
// the mail again.
func TestASecondTryStartsOnlyWithTimeForAWholeOne(t *testing.T) {
	s, server, _ := newRefusalTest(t)
	server.refuses("news@example.com", "553 5.7.1 <news@example.com>: Sender address rejected: not owned by user")
	for _, tc := range []struct {
		name  string
		left  time.Duration
		tries int
	}{
		{"a job that has just started", river.JobTimeoutDefault, 2},
		{"after a slow first refusal", email.SendTimeout, 1},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), tc.left)
		err := s.Send(ctx, resetMail)
		cancel()
		if refused, ok := errors.AsType[*email.Refusal](err); (tc.tries == 1) != (ok && refused.Sender) {
			t.Errorf("%s: Send = %v", tc.name, err)
		}
		if asked, took := server.next(); len(asked) != tc.tries || len(took) != tc.tries-1 {
			t.Errorf("%s: tried %v and got %d mails through, want %d tries", tc.name, asked, len(took), tc.tries)
		}
		if refusal(t, s) == nil {
			t.Errorf("%s: no refusal", tc.name)
		}
	}
}

// during runs a step while its mail is on its way, then lets the server take it.
type during struct{ step func() }

func (d during) Send(context.Context, email.Message) error {
	d.step()
	return nil
}

func TestAnAcceptedMailEndsARefusalFromWhileItWasOnItsWay(t *testing.T) {
	s, _, pool := newRefusalTest(t)
	refusedAt := func(offset string) func() {
		return func() {
			if _, err := pool.Exec(t.Context(), `UPDATE email_settings SET sender_refused_at = now() + $1::interval, sender_refused_code = 553`, offset); err != nil {
				t.Error(err)
			}
		}
	}
	send := map[string]func(*Store) error{
		"test": func(s *Store) error { _, err := s.SendTest(t.Context(), "invite", "me@example.com"); return err },
		"mail": func(s *Store) error { return s.Send(t.Context(), resetMail) },
	}
	for what, send := range send {
		for _, tc := range []struct {
			offset string
			stays  bool
		}{
			{"-1 second", false},
			{"1 minute", true}, // later than the answer to this mail
		} {
			if err := send(NewStore(pool, testConfig, during{refusedAt(tc.offset)})); err != nil {
				t.Fatal(err)
			}
			if r := refusal(t, s); (r != nil) != tc.stays {
				t.Errorf("%s, refused %s from its answer: refusal = %+v, stays should be %v", what, tc.offset, r, tc.stays)
			}
		}
	}
}

func TestALockedRowDoesNotHoldUpAMailThatWentOut(t *testing.T) {
	s, server, pool := newRefusalTest(t)
	server.refuses("news@example.com", "550 no")
	if err := s.Send(t.Context(), resetMail); err != nil || refusal(t, s) == nil {
		t.Fatalf("Send = %v, want a refusal to end", err)
	}
	server.refuses("news@example.com", "")
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), `SELECT FROM email_settings FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*noteTimeout)
	defer cancel()
	if err := s.Send(ctx, resetMail); err != nil || ctx.Err() != nil {
		t.Errorf("Send = %v, job %v, want it done in time", err, ctx.Err())
	}
}

func TestAMailRefusedTwiceKeepsAddressesAndLinksOut(t *testing.T) {
	s, server, pool := newRefusalTest(t)
	server.refuses("news@example.com", "550 5.1.8 sender for <ana@example.com> refused")
	server.refuses("ana@example.com", "554 5.7.1 <ana@example.com> has a blocked link https://admin.example.com/reset#token=s3cret")
	err := s.Send(t.Context(), resetMail)
	if err == nil || err.Error() != "smtp rcpt: 554 5.7.1" {
		t.Errorf("Send = %v, want the last answer without the server's words", err)
	}
	if r := refusal(t, s); r == nil || r.Code != 550 {
		t.Errorf("refusal = %+v, want code 550", r)
	}
	var stored string
	if err := pool.QueryRow(t.Context(), `SELECT to_jsonb(e)::text FROM email_settings e`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "ana@") || strings.Contains(stored, "token") {
		t.Errorf("the settings hold a recipient or a link: %s", stored)
	}
}

// Package emailsettings keeps what an administrator may set about the site's
// mail: the sender, which notifications send mail, and the last check of the
// sender's domain. How mail is delivered (host, user, password) is server
// configuration and never reaches this package. A Store is also the mailer of
// every mail worker: it puts the saved sender on a message and passes it on, and
// when the mail server refuses that sender it sends the mail with MAIL_FROM.
package emailsettings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	netmail "net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/email"
	"gocms/api/internal/notifications"
)

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string           { return e.Msg }
func (e ValidationError) ValidationField() string { return e.Field }

// ErrStale refuses a save of settings that were saved again after the caller read them.
var ErrStale = db.Conflict("email settings changed since they were read; reload them and save again")

// Mailer delivers one message.
type Mailer interface {
	Send(ctx context.Context, m email.Message) error
}

// Config is the mail setup from the server's environment.
type Config struct {
	// Driver is MAIL_DRIVER: smtp, log, or empty when the server sends no mail.
	Driver string
	// From is MAIL_FROM, the sender while none is saved or the saved one is refused.
	From     string
	AdminURL string
}

type Store struct {
	pool     *pgxpool.Pool
	cfg      Config
	fallback netmail.Address
	mailer   Mailer
	// LookupTXT asks DNS for a name's TXT records. Tests replace it.
	LookupTXT func(ctx context.Context, name string) ([]string, error)
}

// NewStore sends through mailer, which is nil when the server sends no mail.
func NewStore(pool *pgxpool.Pool, cfg Config, mailer Mailer) *Store {
	s := &Store{pool: pool, cfg: cfg, mailer: mailer, LookupTXT: net.DefaultResolver.LookupTXT}
	// The configuration checks MAIL_FROM only when a driver is set.
	if a, err := netmail.ParseAddress(cfg.From); err == nil {
		s.fallback = *a
	}
	return s
}

// Settings are the saved choices. An empty SenderName or SenderAddress means
// the one from the environment, an empty ReplyTo no Reply-To header, and an
// empty DKIMSelector that DKIM is not checked.
//
// UpdatedAt is when they were last saved, 1970-01-01 when they never were. A
// save takes the one its caller read, or nil to skip the check for a newer save.
type Settings struct {
	SenderName    string     `json:"sender_name"`
	SenderAddress string     `json:"sender_address"`
	ReplyTo       string     `json:"reply_to"`
	DKIMSelector  string     `json:"dkim_selector"`
	UpdatedAt     *time.Time `json:"updated_at"`
}

// Overview is the settings with what they rest on. Driver is nil when the
// server sends no mail. DomainCheck is nil until the current domain and
// selector have been checked. SenderRefusal is nil unless the mail server's last
// answer about the saved address was a refusal.
type Overview struct {
	Settings
	Driver         *string        `json:"driver"`
	DefaultName    string         `json:"default_name"`
	DefaultAddress string         `json:"default_address"`
	DomainCheck    *DomainCheck   `json:"domain_check"`
	SenderRefusal  *SenderRefusal `json:"sender_refusal"`
}

// SenderRefusal is when the mail server last refused the saved sender address
// for a mail, and its SMTP reply code. Sill sent that mail again with MAIL_FROM.
type SenderRefusal struct {
	RefusedAt time.Time `json:"refused_at"`
	Code      int       `json:"code"`
}

// row is what the database holds, but for the switches.
type row struct {
	Settings
	check       *DomainCheck
	refusedAt   *time.Time
	refusedCode *int
}

const (
	maxNameRunes    = 100
	maxAddressBytes = 254
	maxSelector     = 100
)

var (
	domainRe   = regexp.MustCompile(`^(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)$`)
	selectorRe = regexp.MustCompile(`^(?i:[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?)(?:\.(?i:[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?))*$`)
)

// checkAddress accepts one bare address on a public-looking domain. ParseAddress
// alone lets through non-ASCII addresses, which plain SMTP cannot carry.
func checkAddress(address, field string) error {
	if address == "" {
		return nil
	}
	a, err := netmail.ParseAddress(address)
	ascii := !strings.ContainsFunc(address, func(r rune) bool { return r <= ' ' || r >= utf8.RuneSelf })
	if err != nil || !ascii || a.Address != address || len(address) > maxAddressBytes || !domainRe.MatchString(domainOf(address)) {
		return ValidationError{Msg: field + " must be one email address such as news@example.com, without a name or line breaks", Field: field}
	}
	return nil
}

func domainOf(address string) string {
	return address[strings.LastIndexByte(address, '@')+1:]
}

func (in Settings) validate() error {
	if strings.ContainsFunc(in.SenderName, unicode.IsControl) {
		return ValidationError{Msg: "sender_name must not contain line breaks or other control characters", Field: "sender_name"}
	}
	if utf8.RuneCountInString(in.SenderName) > maxNameRunes {
		return ValidationError{Msg: fmt.Sprintf("sender_name allows at most %d characters", maxNameRunes), Field: "sender_name"}
	}
	if err := checkAddress(in.SenderAddress, "sender_address"); err != nil {
		return err
	}
	if err := checkAddress(in.ReplyTo, "reply_to"); err != nil {
		return err
	}
	if in.DKIMSelector != "" && (len(in.DKIMSelector) > maxSelector || !selectorRe.MatchString(in.DKIMSelector)) {
		return ValidationError{Msg: "dkim_selector must be a name such as s1 or google, without the domain", Field: "dkim_selector"}
	}
	return nil
}

func (s *Store) sender(in Settings) netmail.Address {
	from := s.fallback
	if in.SenderName != "" {
		from.Name = in.SenderName
	}
	if in.SenderAddress != "" {
		from.Address = in.SenderAddress
	}
	return from
}

// ownAddress reports whether in names another address than MAIL_FROM.
func (s *Store) ownAddress(in Settings) bool {
	return in.SenderAddress != "" && !strings.EqualFold(in.SenderAddress, s.fallback.Address)
}

// rowColumns are the columns of a row. Only Put moves updated_at: a switch and a
// domain check leave an open sender form current, and when they create the row
// they set it to 'epoch'.
const rowColumns = `sender_name, sender_address, reply_to, dkim_selector, updated_at, domain_check, sender_refused_at, sender_refused_code`

func (r *row) scan(from pgx.Row) error {
	return from.Scan(&r.SenderName, &r.SenderAddress, &r.ReplyTo, &r.DKIMSelector, &r.UpdatedAt, &r.check, &r.refusedAt, &r.refusedCode)
}

func (s *Store) load(ctx context.Context) (row, error) {
	var r row
	err := r.scan(s.pool.QueryRow(ctx, `SELECT `+rowColumns+` FROM email_settings`))
	if errors.Is(err, pgx.ErrNoRows) {
		return row{Settings: Settings{UpdatedAt: new(time.Unix(0, 0).UTC())}}, nil
	}
	if err != nil {
		return row{}, fmt.Errorf("load email settings: %w", err)
	}
	return r, nil
}

func (s *Store) overview(r row) Overview {
	o := Overview{Settings: r.Settings, DefaultName: s.fallback.Name, DefaultAddress: s.fallback.Address}
	if s.cfg.Driver != "" {
		o.Driver = &s.cfg.Driver
	}
	if r.check != nil && r.check.Domain == s.domain(r.Settings) && r.check.Selector == r.DKIMSelector {
		o.DomainCheck = r.check
	}
	if r.refusedAt != nil && r.refusedCode != nil && o.Driver != nil && s.ownAddress(r.Settings) {
		o.SenderRefusal = &SenderRefusal{RefusedAt: *r.refusedAt, Code: *r.refusedCode}
	}
	return o
}

func (s *Store) Get(ctx context.Context) (Overview, error) {
	r, err := s.load(ctx)
	if err != nil {
		return Overview{}, err
	}
	return s.overview(r), nil
}

// Put replaces the settings. It returns a ValidationError for a value that
// could add a header or that no mail server takes, and ErrStale when they were
// saved after in.UpdatedAt.
func (s *Store) Put(ctx context.Context, in Settings) (Overview, error) {
	if err := in.validate(); err != nil {
		return Overview{}, err
	}
	in.SenderName = strings.TrimSpace(in.SenderName)
	if !email.FromLineFits(s.sender(in)) {
		if in.SenderName != "" {
			return Overview{}, ValidationError{Msg: "sender_name is too long once encoded for mail; use a shorter name", Field: "sender_name"}
		}
		if in.SenderAddress != "" {
			return Overview{}, ValidationError{Msg: "sender_address is too long beside the name in MAIL_FROM; use a shorter address or save a sender_name", Field: "sender_address"}
		}
	}
	var saved row
	// The condition is part of the write, so of two saves made against the same
	// read only one passes.
	err := saved.scan(s.pool.QueryRow(ctx, `
		INSERT INTO email_settings (id, sender_name, sender_address, reply_to, dkim_selector)
		VALUES (true, $1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET sender_name = EXCLUDED.sender_name, sender_address = EXCLUDED.sender_address,
			reply_to = EXCLUDED.reply_to, dkim_selector = EXCLUDED.dkim_selector, updated_at = now(),
			sender_refused_at = CASE WHEN email_settings.sender_address = EXCLUDED.sender_address THEN email_settings.sender_refused_at END,
			sender_refused_code = CASE WHEN email_settings.sender_address = EXCLUDED.sender_address THEN email_settings.sender_refused_code END
		WHERE $5::timestamptz IS NULL OR email_settings.updated_at = $5
		RETURNING `+rowColumns, in.SenderName, in.SenderAddress, in.ReplyTo, in.DKIMSelector, in.UpdatedAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return Overview{}, ErrStale
	}
	if err != nil {
		return Overview{}, fmt.Errorf("save email settings: %w", err)
	}
	return s.overview(saved), nil
}

const (
	// noteTimeout bounds a write of what the mail server thinks of the sender. A
	// mail that went out must not go out again because its job ended there.
	noteTimeout = 3 * time.Second
	// jobSpare is the time a mail's job keeps to record that the mail went out.
	jobSpare = 5 * time.Second
)

// Send delivers m from the saved sender, and once more from MAIL_FROM when the
// mail server refuses that sender and ctx leaves time for a whole second try. It
// returns auth.ErrEmailDeliveryUnavailable when the server sends no mail.
func (s *Store) Send(ctx context.Context, m email.Message) error {
	if s.mailer == nil {
		return auth.ErrEmailDeliveryUnavailable
	}
	r, err := s.load(ctx)
	if err != nil {
		return err
	}
	m = s.address(r.Settings, m)
	err = s.mailer.Send(ctx, m)
	answered := time.Now()
	if err == nil {
		s.senderAccepted(ctx, r.SenderAddress, answered)
		return nil
	}
	refusal, ok := errors.AsType[*email.Refusal](err)
	if !ok || !refusal.Sender || !s.ownAddress(r.Settings) {
		return err
	}
	s.senderRefused(ctx, r.SenderAddress, answered, refusal.Code)
	// A try that is cut off may have delivered the mail, and the job would send it
	// again. A refusal is certain, so the job can start over.
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < email.SendTimeout+jobSpare {
		return err
	}
	m.From = s.fallback.String()
	return s.mailer.Send(ctx, m)
}

// senderRefused notes that the mail server refused address at a time. The mail
// matters more than the note, so a note that cannot be saved is only logged, here
// and in senderAccepted.
func (s *Store) senderRefused(ctx context.Context, address string, at time.Time, code int) {
	ctx, cancel := context.WithTimeout(ctx, noteTimeout)
	defer cancel()
	if _, err := s.pool.Exec(ctx, `UPDATE email_settings SET sender_refused_at = $2, sender_refused_code = $3
		WHERE sender_address = $1`, address, at, code); err != nil {
		slog.WarnContext(ctx, "sender refusal not saved", "event", "email.sender_refusal_not_saved", "err", err)
	}
}

// senderAccepted ends the refusal of address after the mail server took a mail
// from it at a time. A refusal that came later stays.
func (s *Store) senderAccepted(ctx context.Context, address string, at time.Time) {
	ctx, cancel := context.WithTimeout(ctx, noteTimeout)
	defer cancel()
	if _, err := s.pool.Exec(ctx, `UPDATE email_settings SET sender_refused_at = NULL, sender_refused_code = NULL
		WHERE sender_address = $1 AND sender_refused_at <= $2`, address, at); err != nil {
		slog.WarnContext(ctx, "sender refusal not cleared", "event", "email.sender_refusal_not_cleared", "err", err)
	}
}

func (s *Store) address(in Settings, m email.Message) email.Message {
	from := s.sender(in)
	m.From, m.ReplyTo = from.String(), in.ReplyTo
	return m
}

// Mail is one kind of mail Sill sends. Always is true for mail about the
// safety of an account, which nobody can turn off for the site.
type Mail struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Always      bool   `json:"always"`
	Enabled     bool   `json:"enabled"`
}

const (
	keyPasswordReset     = "password_reset"
	keyInvite            = "invite"
	keyEmailChange       = "email_change"
	keyEmailChangeNotice = "email_change_notice"
	keyTwoFactorReminder = "two_factor_reminder"
	keyTwoFactorReset    = "two_factor_reset"
	// keySignedIn is the sign-in alert that ignores a person's own choices. It
	// shares its event with the alert about failed sign-ins alone.
	keySignedIn = "sign_in.after_failures"
)

type catalogEntry struct {
	key, name, description string
	sample                 email.Message
}

// catalog lists every mail in display order, each with a sample.
func (s *Store) catalog(now time.Time) []catalogEntry {
	account := auth.Samples(s.cfg.AdminURL, now)
	events := notifications.Samples(s.cfg.AdminURL, now)
	message := func(m auth.Mail) email.Message { return email.Message{Subject: m.Subject, Text: m.Text} }
	return []catalogEntry{
		{keyPasswordReset, "Password reset", "The link to set a new password, asked for on the sign-in page or sent by an administrator.", message(account.PasswordReset)},
		{keyInvite, "Invitation", "The link to join the admin.", message(account.Invite)},
		{keyEmailChange, "Confirm a new address", "The link that confirms a new sign-in address. It goes to the new address.", message(account.EmailChange)},
		{keyEmailChangeNotice, "Address about to change", "Tells the old address that someone asked to change it.", message(account.EmailChangeNotice)},
		{keyTwoFactorReminder, "Two-step reminder", "Asks someone to set up two-step verification, sent by an administrator from the users list.", message(account.TwoFactorReminder)},
		{keyTwoFactorReset, "Two-step verification reset", "Tells someone that an administrator removed their authenticator app and passkeys.", message(account.TwoFactorReset)},
		{notifications.EventSignInAlert, "Failed sign-ins", "Tells someone about several failed sign-ins in a row on their account, unless they turned their own email off.", events.FailedSignIns},
		{keySignedIn, "Sign-in after failed tries", "Tells someone that a sign-in worked after several failed ones, also when they turned their own email off.", events.SignedInAfterFailures},
		{notifications.EventTokenExpiring, "API token expires soon", "Reminds the owner of an API token a week before it expires.", events.TokenExpiring},
		{notifications.EventInviteRenewal, "New invite requested", "Tells whoever sent an invite that it expired and that the invitee asked for a new one.", events.InviteRenewal},
		{notifications.EventDraftsDigest, "Drafts left by agents", "Lists the drafts that agents left for review, every day at 08:00 in the site’s time zone. It goes only to people who turned it on for themselves.", events.DraftsDigest},
	}
}

// Mails lists every kind of mail and whether the site sends it.
func (s *Store) Mails(ctx context.Context) ([]Mail, error) {
	var off []string
	err := s.pool.QueryRow(ctx, `SELECT events_off FROM email_settings`).Scan(&off)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("load email events: %w", err)
	}
	return s.mails(off), nil
}

func (s *Store) mails(off []string) []Mail {
	var list []Mail
	for _, e := range s.catalog(time.Now()) {
		always := !slices.Contains(notifications.SiteEvents, e.key)
		list = append(list, Mail{
			Key: e.key, Name: e.name, Description: e.description,
			Always: always, Enabled: always || !slices.Contains(off, e.key),
		})
	}
	return list
}

// PutEvents sets the switches named in on and leaves the others as they are. A
// key that is no event, or is always sent, is a ValidationError.
func (s *Store) PutEvents(ctx context.Context, on map[string]bool) ([]Mail, error) {
	named, off := []string{}, []string{}
	for _, m := range s.mails(nil) {
		enabled, sent := on[m.Key]
		if m.Always && sent {
			return nil, ValidationError{Msg: fmt.Sprintf("%s mail is always sent and has no switch", m.Key), Field: "events"}
		}
		if sent && !enabled {
			off = append(off, m.Key)
		}
	}
	for key := range on {
		named = append(named, key)
		if !slices.Contains(notifications.SiteEvents, key) {
			return nil, ValidationError{Msg: fmt.Sprintf("unknown event %q", key), Field: "events"}
		}
	}
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO email_settings (id, events_off, updated_at) VALUES (true, $1, 'epoch')
		ON CONFLICT (id) DO UPDATE SET
			events_off = ARRAY(SELECT e FROM unnest(email_settings.events_off) AS e WHERE e <> ALL ($2::text[])) || EXCLUDED.events_off
		RETURNING events_off`, off, named).Scan(&off); err != nil {
		return nil, fmt.Errorf("save email events: %w", err)
	}
	return s.mails(off), nil
}

// Language is the language of every mail, and of the admin itself.
const Language = "en"

// Preview is one mail as it is sent, with made-up data.
type Preview struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Lang    string `json:"lang"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

func (s *Store) Previews() []Preview {
	var list []Preview
	for _, e := range s.catalog(time.Now()) {
		list = append(list, Preview{Key: e.key, Name: e.name, Lang: Language, Subject: e.sample.Subject, Text: e.sample.Text})
	}
	return list
}

// testTimeout keeps the person who asked for a test from waiting out the longer
// limit a queued mail has.
const testTimeout = 15 * time.Second

// TestResult says whether the mail server took a test mail. Reason is empty
// when it did.
type TestResult struct {
	Sent   bool   `json:"sent"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// SendTest sends the preview of the mail called key to one address, only ever
// from the saved sender. A mail server that refuses it is a result, not an error.
func (s *Store) SendTest(ctx context.Context, key, to string) (TestResult, error) {
	if s.mailer == nil {
		return TestResult{}, auth.ErrEmailDeliveryUnavailable
	}
	all := s.catalog(time.Now())
	i := slices.IndexFunc(all, func(e catalogEntry) bool { return e.key == key })
	if i < 0 {
		return TestResult{}, ValidationError{Msg: "key must name one of the mails in the previews", Field: "key"}
	}
	r, err := s.load(ctx)
	if err != nil {
		return TestResult{}, err
	}
	m := s.address(r.Settings, all[i].sample)
	m.To, m.Subject = to, "[Test] "+m.Subject
	sendCtx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	if err := s.mailer.Send(sendCtx, m); err != nil {
		return TestResult{To: to, Reason: email.Reason(err.Error())}, nil
	}
	s.senderAccepted(ctx, r.SenderAddress, time.Now())
	return TestResult{Sent: true, To: to}, nil
}

// Failure is a mail whose last attempt failed. Kind and Name are those of its
// Mail. Retrying is true while Sill still tries again by itself.
type Failure struct {
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Reason   string    `json:"reason"`
	FailedAt time.Time `json:"failed_at"`
	Retrying bool      `json:"retrying"`
}

// Failures reads the failed mails from the job queue, newest first. The queue
// drops a job a week after its last attempt.
func (s *Store) Failures(ctx context.Context, limit, offset int) ([]Failure, error) {
	kinds := map[string]string{
		auth.PasswordResetMailArgs{}.Kind():     keyPasswordReset,
		auth.InviteMailArgs{}.Kind():            keyInvite,
		auth.EmailChangeMailArgs{}.Kind():       keyEmailChange,
		auth.TwoFactorReminderMailArgs{}.Kind(): keyTwoFactorReminder,
		auth.TwoFactorResetMailArgs{}.Kind():    keyTwoFactorReset,
		notifications.MailArgs{}.Kind():         "notification",
		notifications.DigestMailArgs{}.Kind():   notifications.EventDraftsDigest,
	}
	jobKinds := make([]string, 0, len(kinds))
	for k := range kinds {
		jobKinds = append(jobKinds, k)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT j.kind, COALESCE(j.args ->> 'notice_to', '') <> '',
			COALESCE((j.args ->> 'ignore_preferences')::boolean, false), COALESCE(n.event, ''),
			COALESCE(j.errors[cardinality(j.errors)] ->> 'error', ''),
			COALESCE((j.errors[cardinality(j.errors)] ->> 'at')::timestamptz, j.finalized_at, j.created_at) AS failed_at,
			j.state = 'retryable'
		FROM river_job j
		LEFT JOIN email_outbox o ON o.id = (j.args ->> 'outbox_id')::uuid
		LEFT JOIN notifications n ON n.id = o.notification_id
		WHERE j.kind = ANY($1) AND j.state IN ('discarded', 'retryable')
		ORDER BY failed_at DESC, j.id DESC
		LIMIT $2 OFFSET $3`, jobKinds, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list failed mail: %w", err)
	}
	names := map[string]string{"notification": "Notification"}
	for _, m := range s.mails(nil) {
		names[m.Key] = m.Name
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Failure, error) {
		var f Failure
		var notice, ignoresPreferences bool
		var kind, event, errText string
		if err := row.Scan(&kind, &notice, &ignoresPreferences, &event, &errText, &f.FailedAt, &f.Retrying); err != nil {
			return Failure{}, err
		}
		f.Kind = kinds[kind]
		switch {
		case notice:
			f.Kind = keyEmailChangeNotice
		case event == notifications.EventSignInAlert && ignoresPreferences:
			f.Kind = keySignedIn
		case names[event] != "":
			f.Kind = event
		}
		f.Name, f.Reason = names[f.Kind], email.Reason(errText)
		return f, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list failed mail: %w", err)
	}
	return list, nil
}

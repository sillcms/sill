package emailsettings

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
	"unicode"
)

// What a check says about one DNS record. StatusUnknown means that nothing was
// learned: DNS did not answer, or there is no selector to look up.
const (
	StatusFound   = "found"
	StatusMissing = "missing"
	StatusWrong   = "wrong"
	StatusUnknown = "unknown"
)

// Record is the result for one of the records receivers read about a sender.
// Found holds what DNS answered, made printable and cut short. Value is what to
// set, or empty when nothing needs to change.
type Record struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Status  string   `json:"status"`
	Message string   `json:"message"`
	Found   []string `json:"found"`
	Value   string   `json:"value"`
}

// DomainCheck is the last look at a sender's domain.
type DomainCheck struct {
	Domain    string    `json:"domain"`
	Selector  string    `json:"selector"`
	CheckedAt time.Time `json:"checked_at"`
	Records   []Record  `json:"records"`
}

const (
	lookupTimeout = 8 * time.Second
	maxShown      = 3
	maxShownRunes = 500
	// maxParents bounds the walk up from a deep subdomain to the DMARC record
	// that covers it.
	maxParents = 4
)

const (
	spfExample   = "v=spf1 include:<name from your mail provider> ~all"
	dkimExample  = "v=DKIM1; k=rsa; p=<public key from your mail provider>"
	dmarcExample = "v=DMARC1; p=none"
)

func (s *Store) domain(in Settings) string {
	return strings.ToLower(domainOf(s.sender(in).Address))
}

// CheckDomain looks up SPF, DKIM and DMARC for the domain mail is sent from and
// stores the result. It asks DNS for TXT records only; a CNAME on the way is
// followed by the DNS server that answers.
func (s *Store) CheckDomain(ctx context.Context) (DomainCheck, error) {
	in, err := s.load(ctx)
	if err != nil {
		return DomainCheck{}, err
	}
	domain := s.domain(in.Settings)
	if !domainRe.MatchString(domain) {
		return DomainCheck{}, ValidationError{Msg: "save a sender address on a public domain first", Field: "sender_address"}
	}
	check := DomainCheck{Domain: domain, Selector: in.DKIMSelector, Records: make([]Record, 3)}
	lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() { check.Records[0] = s.checkSPF(lookupCtx, domain) })
	wg.Go(func() { check.Records[1] = s.checkDKIM(lookupCtx, domain, in.DKIMSelector) })
	wg.Go(func() { check.Records[2] = s.checkDMARC(lookupCtx, domain) })
	wg.Wait()
	check.CheckedAt = time.Now().UTC()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO email_settings (id, domain_check, updated_at) VALUES (true, $1, 'epoch')
		ON CONFLICT (id) DO UPDATE SET domain_check = EXCLUDED.domain_check`, check); err != nil {
		return DomainCheck{}, fmt.Errorf("save domain check: %w", err)
	}
	return check, nil
}

// lookup returns the TXT records of name, none when it does not exist. The
// final dot keeps the server's own search domains out of the question.
func (s *Store) lookup(ctx context.Context, name string) ([]string, error) {
	records, err := s.LookupTXT(ctx, name+".")
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return nil, nil
	}
	return records, err
}

func (r Record) with(status, message, value string, found ...string) Record {
	r.Status, r.Message, r.Found = status, message, []string{}
	// Cut or altered, a record to copy would be a broken one.
	if printable(value) == value {
		r.Value = value
	}
	for _, f := range found[:min(len(found), maxShown)] {
		r.Found = append(r.Found, printable(f))
	}
	return r
}

func (r Record) unanswered() Record {
	return r.with(StatusUnknown, "DNS gave no answer. Check again in a minute.", "")
}

// printable makes a DNS answer safe to store and to show: PostgreSQL refuses a
// NUL, and a direction mark could reorder the text around it.
func printable(text string) string {
	var b strings.Builder
	n := 0
	for _, r := range text {
		if n == maxShownRunes {
			b.WriteRune('…')
			break
		}
		if !unicode.IsPrint(r) {
			r = unicode.ReplacementChar
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// matching returns the records that contain marker in any case. A domain's TXT
// records also hold values that have nothing to do with mail.
func matching(records []string, marker string) []string {
	var out []string
	for _, r := range records {
		if strings.Contains(strings.ToLower(r), marker) {
			out = append(out, r)
		}
	}
	return out
}

func (s *Store) checkSPF(ctx context.Context, domain string) Record {
	rec := Record{Type: "SPF", Name: domain}
	answers, err := s.lookup(ctx, domain)
	if err != nil {
		return rec.unanswered()
	}
	found := matching(answers, "v=spf1")
	switch len(found) {
	case 0:
		return rec.with(StatusMissing, "Add a TXT record that lists who may send for this domain. Your mail provider gives the name after include.", spfExample)
	case 1:
	default:
		return rec.with(StatusWrong, "There is more than one SPF record, so receivers ignore them all. Keep one that holds the parts of each.", mergeSPF(found), found...)
	}
	terms := strings.Fields(strings.ToLower(found[0]))
	if terms[0] != "v=spf1" || strings.TrimSpace(found[0]) != found[0] {
		return rec.with(StatusWrong, "The record must start with v=spf1 and a space.", spfExample, found...)
	}
	allows := false
	for _, t := range terms[1:] {
		allows = allows || (!strings.HasPrefix(t, "-") && !strings.HasSuffix(t, "all"))
		if t == "all" || t == "+all" {
			return rec.with(StatusWrong, "This record lets every server send for the domain. End it with ~all instead.", mergeSPF(found), found...)
		}
	}
	if !allows {
		return rec.with(StatusWrong, "This record lets no server send for the domain. Add the one your mail provider asks for.", spfExample, found...)
	}
	return rec.with(StatusFound, "Sill sees the record but cannot tell whether it covers your mail server. Compare it with what your mail provider asks for.", "", found...)
}

// mergeSPF puts the parts of every record in one, each once, ending in ~all. A
// redirect has no effect in a record with all, so it becomes an include.
func mergeSPF(records []string) string {
	seen := map[string]bool{"v=spf1": true}
	merged := []string{"v=spf1"}
	for _, r := range records {
		for _, term := range strings.Fields(r) {
			key := strings.ToLower(term)
			if target, ok := strings.CutPrefix(key, "redirect="); ok {
				term, key = "include:"+target, "include:"+target
			}
			if seen[key] || strings.TrimLeft(key, "+-~?") == "all" {
				continue
			}
			seen[key] = true
			merged = append(merged, term)
		}
	}
	value := strings.Join(append(merged, "~all"), " ")
	if len(value) > maxShownRunes {
		return spfExample // cut short it would be a broken record
	}
	return value
}

// tags reads a DKIM or DMARC record's name=value list.
func tags(record string) map[string]string {
	out := map[string]string{}
	for part := range strings.SplitSeq(record, ";") {
		name, value, _ := strings.Cut(part, "=")
		out[strings.ToLower(strings.TrimSpace(name))] = strings.TrimSpace(value)
	}
	return out
}

func (s *Store) checkDKIM(ctx context.Context, domain, selector string) Record {
	rec := Record{Type: "DKIM"}
	if selector == "" {
		return rec.with(StatusUnknown, "Save the DKIM selector your mail provider gave you, then check again.", "")
	}
	rec.Name = strings.ToLower(selector) + "._domainkey." + domain
	answers, err := s.lookup(ctx, rec.Name)
	if err != nil {
		return rec.unanswered()
	}
	switch len(answers) {
	case 0:
		return rec.with(StatusMissing, "Add the record your mail provider gives for this selector. Some give a CNAME instead of a TXT record; both work.", dkimExample)
	case 1:
	default:
		return rec.with(StatusWrong, "There is more than one record at this name. Keep only the one from your mail provider.", dkimExample, answers...)
	}
	t := tags(answers[0])
	key, hasKey := t["p"]
	version, hasVersion := t["v"]
	key = strings.Join(strings.Fields(key), "")
	_, badKey := base64.StdEncoding.DecodeString(key)
	switch {
	case !hasKey || (hasVersion && version != "DKIM1"):
		return rec.with(StatusWrong, "The record at this name is not a DKIM key.", dkimExample, answers...)
	case key == "":
		return rec.with(StatusWrong, "The key is empty, which marks it as revoked.", dkimExample, answers...)
	case badKey != nil:
		return rec.with(StatusWrong, "The key is cut off or has a typing error. Copy it from your mail provider again.", dkimExample, answers...)
	}
	return rec.with(StatusFound, "The selector has a public key.", "", answers...)
}

// checkDMARC looks at the domain and then at its parents, as receivers do for a
// subdomain without a record of its own.
func (s *Store) checkDMARC(ctx context.Context, domain string) Record {
	rec := Record{Type: "DMARC"}
	host := domain
	for range maxParents + 1 {
		rec.Name = "_dmarc." + host
		answers, err := s.lookup(ctx, rec.Name)
		if err != nil {
			return rec.unanswered()
		}
		if found := matching(answers, "dmarc1"); len(found) > 0 {
			return judgeDMARC(rec, host != domain, found)
		}
		_, parent, _ := strings.Cut(host, ".")
		if !strings.Contains(parent, ".") {
			break
		}
		host = parent
	}
	rec.Name = "_dmarc." + domain
	return rec.with(StatusMissing, "Add a TXT record that says what receivers do with mail that fails the other two checks. Start with none and tighten it later.", dmarcExample)
}

func judgeDMARC(rec Record, fromParent bool, found []string) Record {
	if len(found) > 1 {
		value := dmarcExample
		for _, f := range found {
			if judgeDMARC(rec, false, []string{f}).Status == StatusFound {
				value = f
				break
			}
		}
		return rec.with(StatusWrong, "There is more than one DMARC record, so receivers ignore them all. Keep one.", value, found...)
	}
	t := tags(found[0])
	first, _, _ := strings.Cut(found[0], ";")
	policy := strings.ToLower(t["p"])
	switch {
	case strings.Join(strings.Fields(first), "") != "v=DMARC1":
		return rec.with(StatusWrong, "The record must start with v=DMARC1.", dmarcExample, found...)
	case policy != "none" && policy != "quarantine" && policy != "reject":
		return rec.with(StatusWrong, "The policy (p) must be none, quarantine or reject.", dmarcExample, found...)
	}
	message := "The domain has a policy."
	if fromParent {
		message = "The policy of the parent domain covers this one."
	}
	return rec.with(StatusFound, message, "", found...)
}

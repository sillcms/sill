package comments

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/redirects"
)

// FormTokenLifetime is how long a rendered form stays sendable. Twelve hours
// covers a page left open overnight without making the token a permanent
// capability; it only proves which form the server rendered.
const FormTokenLifetime = 12 * time.Hour

// minFormAge is the time under which a sent form counts as a bot's.
const minFormAge = 3 * time.Second

// submitLockTimeout is how long a visitor's comment waits for the entry's row.
// Each waiting comment holds a database connection that editors need.
const submitLockTimeout = 2 * time.Second

// submitSlots bounds the submissions of one process that can be in their
// database transaction at once. The rest answer busy at once instead of taking
// the remaining connections while an entry save holds a row.
var submitSlots = make(chan struct{}, 4)

var (
	ErrBadToken = errors.New("the comment form token is old or changed")
	// ErrOldToken is an ErrBadToken whose signature still holds.
	ErrOldToken = fmt.Errorf("%w: past its lifetime", ErrBadToken)
	ErrNotOpen  = db.NotFound("comments are not open for this entry")
	errBusy     = db.Conflict("The site is busy, so your comment was not sent. Send it again in a moment.")
)

// TokenSigner signs and verifies the form token. The token carries no writer
// data: only the entry, the comment it answers and when the form was rendered.
type TokenSigner struct {
	key []byte
	// Now reads the clock; nil uses time.Now. Tests set it.
	Now func() time.Time
}

func NewTokenSigner(secret string) *TokenSigner {
	return &TokenSigner{key: []byte(secret)}
}

func (s *TokenSigner) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Sign returns the token for a form rendered at the signer's present time.
func (s *TokenSigner) Sign(entryID uuid.UUID, parentID *uuid.UUID) string {
	return s.signAt(entryID, parentID, s.now())
}

// Renew replaces an old token. The writer already spent longer than
// minFormAge on that form, so sending again at once must not count as a bot.
func (s *TokenSigner) Renew(old FormToken) string {
	return s.signAt(old.EntryID, old.ParentID, s.now().Add(-minFormAge))
}

func (s *TokenSigner) signAt(entryID uuid.UUID, parentID *uuid.UUID, created time.Time) string {
	parent := "-"
	if parentID != nil {
		parent = parentID.String()
	}
	payload := strings.Join([]string{"v1", entryID.String(), parent, strconv.FormatInt(created.UnixNano(), 10)}, "\n")
	mac := hmac.New(sha256.New, s.key)
	_, _ = mac.Write([]byte("sill-comment-form-v1\x00"))
	_, _ = mac.Write([]byte(payload))
	encoding := base64.RawURLEncoding
	return encoding.EncodeToString([]byte(payload)) + "." + encoding.EncodeToString(mac.Sum(nil))
}

// FormToken is what a verified token carries.
type FormToken struct {
	EntryID   uuid.UUID
	ParentID  *uuid.UUID
	CreatedAt time.Time
}

// Parse verifies token and its lifetime. A token too far in the future is
// changed, not fresh. With ErrOldToken it still returns what the token carries.
func (s *TokenSigner) Parse(token string) (FormToken, error) {
	encoded, sigText, ok := strings.Cut(token, ".")
	if !ok {
		return FormToken{}, ErrBadToken
	}
	encoding := base64.RawURLEncoding
	payload, err := encoding.DecodeString(encoded)
	if err != nil {
		return FormToken{}, ErrBadToken
	}
	sig, err := encoding.DecodeString(sigText)
	if err != nil {
		return FormToken{}, ErrBadToken
	}
	mac := hmac.New(sha256.New, s.key)
	_, _ = mac.Write([]byte("sill-comment-form-v1\x00"))
	_, _ = mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return FormToken{}, ErrBadToken
	}
	parts := strings.Split(string(payload), "\n")
	if len(parts) != 4 || parts[0] != "v1" {
		return FormToken{}, ErrBadToken
	}
	entryID, err := uuid.Parse(parts[1])
	if err != nil || entryID.String() != parts[1] {
		return FormToken{}, ErrBadToken
	}
	var parentID *uuid.UUID
	if parts[2] != "-" {
		parent, err := uuid.Parse(parts[2])
		if err != nil || parent.String() != parts[2] {
			return FormToken{}, ErrBadToken
		}
		parentID = &parent
	}
	unix, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return FormToken{}, ErrBadToken
	}
	created := time.Unix(0, unix)
	now := s.now()
	if now.Before(created.Add(-time.Minute)) {
		return FormToken{}, ErrBadToken
	}
	out := FormToken{EntryID: entryID, ParentID: parentID, CreatedAt: created}
	if now.Sub(created) > FormTokenLifetime {
		return out, ErrOldToken
	}
	return out, nil
}

// StripControls removes the direction controls and invisible characters that
// can make one name look like another, and every other control character except
// line breaks and tabs. A form sends each line break as CRLF; it becomes the one
// character the writer typed. The joiners U+200C and U+200D stay: Persian words
// and joined emoji need them.
func StripControls(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == 0x200b || r == 0x2060 || r == 0xfeff {
			return -1
		}
		return r
	}, strings.ReplaceAll(text, "\r\n", "\n"))
}

// blankLetters are the letters and symbols that show nothing: the Hangul fillers
// and the empty Braille pattern.
const blankLetters = "\u115f\u1160\u3164\uffa0\u2800"

// hasVisibleText reports whether text shows at least one character of its own.
func hasVisibleText(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool {
		return unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) && !strings.ContainsRune(blankLetters, r)
	}) >= 0
}

func checkLength(field, label, text string, min, max int) error {
	if !utf8.ValidString(text) {
		return ValidationError{Msg: label + " is not valid text", Field: field}
	}
	if n := utf8.RuneCountInString(text); n < min || n > max || !hasVisibleText(text) {
		return ValidationError{Msg: label + " must be " + strconv.Itoa(min) + " to " + strconv.Itoa(max) + " characters", Field: field}
	}
	return nil
}

var linkPattern = regexp.MustCompile(`(?i)\b(?:https?://(?:www\.)?|www\.)`)

func linkCount(text string) int {
	return len(linkPattern.FindAllString(text, -1))
}

// HasBlockedWord reports whether text contains one of words, folding case as
// the admin's "contains" means. It lives here so every form of comment input
// uses the same rule.
func HasBlockedWord(text string, words []string) bool {
	folded := strings.ToLower(text)
	for _, word := range words {
		if word != "" && strings.Contains(folded, strings.ToLower(word)) {
			return true
		}
	}
	return false
}

// SubmissionInput is one sent form after its token verified. Website is the
// hidden trap field.
type SubmissionInput struct {
	Token   FormToken
	Name    string
	Email   string
	Body    string
	Website string
	Now     time.Time
}

// SubmissionResult says what was stored; callers never tell the writer which.
type SubmissionResult struct {
	State     string
	Duplicate bool
}

type storedFormSettings struct {
	Enabled      bool     `json:"enabled"`
	Types        []string `json:"types"`
	BlockedWords []string `json:"blocked_words"`
}

// FormTarget is the public data a rendered form needs.
type FormTarget struct {
	EntryID uuid.UUID      `json:"entry_id"`
	Lang    string         `json:"lang"`
	Title   string         `json:"title"`
	Path    string         `json:"path"`
	Parent  *PublicComment `json:"parent,omitempty"`
}

// FormTarget reads what rendering a form needs, or ErrNotOpen when the form
// must answer 404. A named parent must be an approved first comment of the
// same entry.
func (s *Store) FormTarget(ctx context.Context, entryID uuid.UUID, parentID *uuid.UUID) (FormTarget, error) {
	var target FormTarget
	var typ, slug, urlPrefix string
	var homepage, isDefault bool
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT entries.type, entries.lang, entries.title, entries.slug, `+redirects.IsHomepage+`, l.url_prefix, l.is_default,
		COALESCE((SELECT comments FROM site_settings WHERE id = true), '{"enabled": false, "types": [], "blocked_words": []}'::jsonb)
		FROM entries JOIN languages l ON l.code = entries.lang
		WHERE entries.id = $1 AND entries.status = 'published' AND l.active AND NOT entries.comments_closed`, entryID).
		Scan(&typ, &target.Lang, &target.Title, &slug, &homepage, &urlPrefix, &isDefault, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return FormTarget{}, ErrNotOpen
	}
	if err != nil {
		return FormTarget{}, err
	}
	settings, err := decodeFormSettings(raw)
	if err != nil || !settings.Enabled {
		return FormTarget{}, ErrNotOpen
	}
	if !slices.Contains(settings.Types, typ) {
		return FormTarget{}, ErrNotOpen
	}
	target.EntryID = entryID
	target.Path = redirects.EntryPath(redirects.EntryRef{Type: typ, Slug: slug, Lang: target.Lang, Homepage: homepage}, []redirects.Language{{Code: target.Lang, URLPrefix: urlPrefix, IsDefault: isDefault}})
	if parentID == nil {
		return target, nil
	}
	var parent PublicComment
	err = s.pool.QueryRow(ctx, `SELECT id, name, body, created_at FROM comments
		WHERE id = $1 AND entry_id = $2 AND parent_id IS NULL AND state = 'approved'`, *parentID, entryID).
		Scan(&parent.ID, &parent.Name, &parent.Body, &parent.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return FormTarget{}, ErrNotOpen
	}
	if err != nil {
		return FormTarget{}, err
	}
	target.Parent = &parent
	return target, nil
}

func decodeFormSettings(raw []byte) (storedFormSettings, error) {
	out := storedFormSettings{Types: []string{}, BlockedWords: []string{}}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

// Submit stores one visitor comment as pending or spam, or nothing when the
// entry stopped accepting comments. The entry row is locked in the inserting
// transaction, so a close or deletion that commits first is seen; one that
// commits after the insert is ordered after it. Nothing is published here.
//
// It waits only for the entry's row and the row of the comment it answers. An
// advisory lock on a hash of the text would not be: hashtextextended can be run
// backwards, so a visitor could aim at a lock the server uses itself.
func (s *Store) Submit(ctx context.Context, in SubmissionInput) (SubmissionResult, error) {
	name := strings.TrimSpace(StripControls(in.Name))
	body := strings.TrimSpace(StripControls(in.Body))
	email := NormalizeEmail(in.Email)
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	if err := cmp.Or(checkLength("name", "name", name, 1, 80), checkEmail(email), checkLength("body", "comment", body, 1, 5000)); err != nil {
		// A form that is gone says so before it says what is wrong with the text.
		if _, gone := s.FormTarget(ctx, in.Token.EntryID, in.Token.ParentID); gone != nil {
			return SubmissionResult{}, gone
		}
		return SubmissionResult{}, err
	}
	select {
	case submitSlots <- struct{}{}:
		defer func() { <-submitSlots }()
	default:
		return SubmissionResult{}, errBusy
	}
	result, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (SubmissionResult, error) {
		if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, submitLockTimeout.String()); err != nil {
			return SubmissionResult{}, err
		}
		var typ string
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT e.type,
			COALESCE((SELECT comments FROM site_settings WHERE id = true), '{"enabled": false, "types": [], "blocked_words": []}'::jsonb)
			FROM entries e JOIN languages l ON l.code = e.lang
			WHERE e.id = $1 AND e.status = 'published' AND l.active AND NOT e.comments_closed
			FOR NO KEY UPDATE OF e`, in.Token.EntryID).Scan(&typ, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return SubmissionResult{}, ErrNotOpen
		}
		if err != nil {
			return SubmissionResult{}, err
		}
		settings, err := decodeFormSettings(raw)
		if err != nil || !settings.Enabled || !slices.Contains(settings.Types, typ) {
			return SubmissionResult{}, ErrNotOpen
		}
		if in.Token.ParentID != nil {
			var ok bool
			err := tx.QueryRow(ctx, `SELECT parent_id IS NULL AND state = 'approved' FROM comments
				WHERE id = $1 AND entry_id = $2 FOR UPDATE`, *in.Token.ParentID, in.Token.EntryID).Scan(&ok)
			if errors.Is(err, pgx.ErrNoRows) {
				return SubmissionResult{}, ErrNotOpen
			}
			if err != nil {
				return SubmissionResult{}, err
			}
			if !ok {
				return SubmissionResult{}, ErrNotOpen
			}
		}
		// Comments of one entry take turns on its row, so of two identical ones
		// the second sees the first here. lower(email) is what the index holds.
		var existing uuid.UUID
		err = tx.QueryRow(ctx, `SELECT id FROM comments WHERE entry_id = $1 AND lower(email) = lower($2) AND body = $3 LIMIT 1`, in.Token.EntryID, email, body).Scan(&existing)
		if err == nil {
			return SubmissionResult{State: StatePending, Duplicate: true}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return SubmissionResult{}, err
		}
		state := StatePending
		if in.Website != "" || now.Sub(in.Token.CreatedAt) < minFormAge || linkCount(body) > 2 || HasBlockedWord(name+"\n"+body, settings.BlockedWords) {
			state = StateSpam
		}
		if _, err := tx.Exec(ctx, `INSERT INTO comments (id, entry_id, parent_id, name, email, body, state)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, uuid.New(), in.Token.EntryID, in.Token.ParentID, name, email, body, state); err != nil {
			return SubmissionResult{}, err
		}
		return SubmissionResult{State: state}, nil
	})
	if db.IsLockTimeout(err) {
		return SubmissionResult{}, errBusy
	}
	return result, err
}

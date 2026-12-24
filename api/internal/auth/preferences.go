package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// CapPreferencesManageOwn lets a user read and replace their own admin
// preferences. Every role has it; an OAuth token has it only when granted.
const CapPreferencesManageOwn Capability = "preferences:manage_own"

const maxHomeSections = 50

var (
	adminLocaleRe   = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)
	homeSectionIDRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	unknownFieldRe  = regexp.MustCompile(`unknown field "([^"]+)"`)
)

// Preferences are one user's admin interface choices. An empty AdminLocale
// means the admin's default language; HomeSections lists the Home sections in
// display order, and a section missing from it keeps the admin's default place.
// EditorFocusMode remembers whether the entry editor opens in focus mode.
type Preferences struct {
	AdminLocale     string        `json:"admin_locale"`
	HomeSections    []HomeSection `json:"home_sections"`
	EditorFocusMode bool          `json:"editor_focus_mode"`
}

type HomeSection struct {
	ID      string `json:"id"`
	Visible bool   `json:"visible"`
}

// Raw fields tell an omitted key, which resets or keeps the preference, from an
// explicit null, which is rejected; pointers cannot tell the two apart.
type preferencesWire struct {
	AdminLocale     json.RawMessage `json:"admin_locale"`
	HomeSections    json.RawMessage `json:"home_sections"`
	EditorFocusMode json.RawMessage `json:"editor_focus_mode"`
}

type homeSectionWire struct {
	ID      *string `json:"id"`
	Visible *bool   `json:"visible"`
}

// PreferencesPatch holds the preferences a request named; a nil field was
// left out.
type PreferencesPatch struct {
	AdminLocale     *string
	HomeSections    []HomeSection
	EditorFocusMode *bool
}

// DecodePreferences reads a preferences body, rejecting unknown keys, nulls
// and invalid values with a ValidationError. An omitted key gets its default.
func DecodePreferences(r io.Reader) (Preferences, error) {
	p := Preferences{HomeSections: []HomeSection{}}
	in, err := DecodePreferencesPatch(r)
	if err != nil {
		return p, err
	}
	if in.AdminLocale != nil {
		p.AdminLocale = *in.AdminLocale
	}
	if in.HomeSections != nil {
		p.HomeSections = in.HomeSections
	}
	if in.EditorFocusMode != nil {
		p.EditorFocusMode = *in.EditorFocusMode
	}
	return p, nil
}

// DecodePreferencesPatch reads a preferences body as DecodePreferences does,
// but leaves an omitted key nil.
func DecodePreferencesPatch(r io.Reader) (PreferencesPatch, error) {
	var p PreferencesPatch
	var w *preferencesWire
	if err := decodeStrict(r, &w); err != nil {
		return p, err
	}
	if w == nil {
		return p, ValidationError{Msg: "body must be a JSON object"}
	}
	if w.AdminLocale != nil {
		var locale string
		if err := decodeNonNull(w.AdminLocale, &locale, "admin_locale"); err != nil {
			return p, err
		}
		if locale != "" && (len(locale) > 35 || !adminLocaleRe.MatchString(locale)) {
			return p, ValidationError{Msg: "admin_locale must be a language tag such as en or he", Field: "admin_locale"}
		}
		p.AdminLocale = &locale
	}
	if w.EditorFocusMode != nil {
		var on bool
		if err := decodeNonNull(w.EditorFocusMode, &on, "editor_focus_mode"); err != nil {
			return p, err
		}
		p.EditorFocusMode = &on
	}
	if w.HomeSections == nil {
		return p, nil
	}
	var sections []homeSectionWire
	if err := decodeNonNull(w.HomeSections, &sections, "home_sections"); err != nil {
		return p, err
	}
	if len(sections) > maxHomeSections {
		return p, ValidationError{Msg: fmt.Sprintf("home_sections allows at most %d sections", maxHomeSections), Field: "home_sections"}
	}
	p.HomeSections = make([]HomeSection, 0, len(sections))
	seen := make(map[string]bool, len(sections))
	for _, s := range sections {
		if s.ID == nil || !homeSectionIDRe.MatchString(*s.ID) {
			return p, ValidationError{Msg: "each home section needs an id of lower-case letters, digits, - or _", Field: "home_sections"}
		}
		if s.Visible == nil {
			return p, ValidationError{Msg: fmt.Sprintf("home section %q needs visible true or false", *s.ID), Field: "home_sections"}
		}
		if seen[*s.ID] {
			return p, ValidationError{Msg: fmt.Sprintf("home section %q is listed twice", *s.ID), Field: "home_sections"}
		}
		seen[*s.ID] = true
		p.HomeSections = append(p.HomeSections, HomeSection{ID: *s.ID, Visible: *s.Visible})
	}
	return p, nil
}

func decodeNonNull(raw json.RawMessage, v any, field string) error {
	if string(raw) == "null" {
		return ValidationError{Msg: field + " must not be null", Field: field}
	}
	return decodeStrict(bytes.NewReader(raw), v)
}

func decodeStrict(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if m := unknownFieldRe.FindStringSubmatch(err.Error()); m != nil {
			return ValidationError{Msg: fmt.Sprintf("unknown preference %q", m[1]), Field: m[1]}
		}
		return ValidationError{Msg: "invalid JSON body"}
	}
	if _, err := dec.Token(); err != io.EOF {
		return ValidationError{Msg: "invalid JSON body"}
	}
	return nil
}

// Preferences returns the user's saved preferences, or the empty defaults
// when the user has saved none.
func (s *Store) Preferences(ctx context.Context, userID uuid.UUID) (Preferences, error) {
	p := Preferences{HomeSections: []HomeSection{}}
	err := s.pool.QueryRow(ctx,
		`SELECT admin_locale, home_sections, editor_focus_mode FROM user_preferences WHERE user_id = $1`, userID,
	).Scan(&p.AdminLocale, &p.HomeSections, &p.EditorFocusMode)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return Preferences{}, fmt.Errorf("load preferences: %w", err)
	}
	return p, nil
}

// PutPreferences replaces the user's preferences with p, which must come from
// DecodePreferences.
func (s *Store) PutPreferences(ctx context.Context, userID uuid.UUID, p Preferences) (Preferences, error) {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO user_preferences (user_id, admin_locale, home_sections, editor_focus_mode)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE
		SET admin_locale = EXCLUDED.admin_locale, home_sections = EXCLUDED.home_sections,
			editor_focus_mode = EXCLUDED.editor_focus_mode, updated_at = now()`,
		userID, p.AdminLocale, p.HomeSections, p.EditorFocusMode)
	if err != nil {
		return Preferences{}, fmt.Errorf("save preferences: %w", err)
	}
	return p, nil
}

// PatchPreferences changes only the preferences p names, in one statement, so
// it cannot undo a change another client makes to the others at the same time.
// p must come from DecodePreferencesPatch.
func (s *Store) PatchPreferences(ctx context.Context, userID uuid.UUID, p PreferencesPatch) (Preferences, error) {
	// A nil slice would encode as the JSON value null, not as SQL NULL.
	var sections any
	if p.HomeSections != nil {
		sections = p.HomeSections
	}
	var out Preferences
	err := s.pool.QueryRow(ctx, `
		INSERT INTO user_preferences AS up (user_id, admin_locale, home_sections, editor_focus_mode)
		VALUES ($1, coalesce($2, ''), coalesce($3::jsonb, '[]'), coalesce($4, false))
		ON CONFLICT (user_id) DO UPDATE
		SET admin_locale = coalesce($2, up.admin_locale), home_sections = coalesce($3::jsonb, up.home_sections),
			editor_focus_mode = coalesce($4, up.editor_focus_mode), updated_at = now()
		RETURNING admin_locale, home_sections, editor_focus_mode`,
		userID, p.AdminLocale, sections, p.EditorFocusMode,
	).Scan(&out.AdminLocale, &out.HomeSections, &out.EditorFocusMode)
	if err != nil {
		return Preferences{}, fmt.Errorf("change preferences: %w", err)
	}
	return out, nil
}

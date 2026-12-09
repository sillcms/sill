package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const maxHomeSections = 50

var (
	adminLocaleRe   = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)
	homeSectionIDRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	unknownFieldRe  = regexp.MustCompile(`unknown field "([^"]+)"`)
)

// Preferences are one user's admin interface choices. An empty AdminLocale
// means the admin's default language; HomeSections lists the Home sections in
// display order, and a section missing from it keeps the admin's default place.
type Preferences struct {
	AdminLocale  string        `json:"admin_locale"`
	HomeSections []HomeSection `json:"home_sections"`
}

type HomeSection struct {
	ID      string `json:"id"`
	Visible bool   `json:"visible"`
}

// DecodePreferences reads a preferences body, rejecting unknown keys and
// invalid values with a ValidationError.
func DecodePreferences(r io.Reader) (Preferences, error) {
	var p Preferences
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		if m := unknownFieldRe.FindStringSubmatch(err.Error()); m != nil {
			return p, ValidationError{Msg: fmt.Sprintf("unknown preference %q", m[1]), Field: m[1]}
		}
		return p, ValidationError{Msg: "invalid JSON body"}
	}
	if _, err := dec.Token(); err != io.EOF {
		return p, ValidationError{Msg: "invalid JSON body"}
	}
	if p.AdminLocale != "" && (len(p.AdminLocale) > 35 || !adminLocaleRe.MatchString(p.AdminLocale)) {
		return p, ValidationError{Msg: "admin_locale must be a language tag such as en or he", Field: "admin_locale"}
	}
	if len(p.HomeSections) > maxHomeSections {
		return p, ValidationError{Msg: fmt.Sprintf("home_sections allows at most %d sections", maxHomeSections), Field: "home_sections"}
	}
	seen := make(map[string]bool, len(p.HomeSections))
	for _, s := range p.HomeSections {
		if !homeSectionIDRe.MatchString(s.ID) {
			return p, ValidationError{Msg: fmt.Sprintf("home section id %q must be lower-case letters, digits, - or _", s.ID), Field: "home_sections"}
		}
		if seen[s.ID] {
			return p, ValidationError{Msg: fmt.Sprintf("home section %q is listed twice", s.ID), Field: "home_sections"}
		}
		seen[s.ID] = true
	}
	if p.HomeSections == nil {
		p.HomeSections = []HomeSection{}
	}
	return p, nil
}

// Preferences returns the user's saved preferences, or the empty defaults
// when the user has saved none.
func (s *Store) Preferences(ctx context.Context, userID uuid.UUID) (Preferences, error) {
	p := Preferences{HomeSections: []HomeSection{}}
	err := s.pool.QueryRow(ctx,
		`SELECT admin_locale, home_sections FROM user_preferences WHERE user_id = $1`, userID,
	).Scan(&p.AdminLocale, &p.HomeSections)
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
		INSERT INTO user_preferences (user_id, admin_locale, home_sections)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET admin_locale = EXCLUDED.admin_locale, home_sections = EXCLUDED.home_sections, updated_at = now()`,
		userID, p.AdminLocale, p.HomeSections)
	if err != nil {
		return Preferences{}, fmt.Errorf("save preferences: %w", err)
	}
	return p, nil
}

package auth

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the runtime image ships no zoneinfo, and time_zone is validated against it

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// Profile is the signed-in user's own view of their account.
type Profile struct {
	User
	DisplayName   string     `json:"display_name"`
	AdminLanguage string     `json:"admin_language"`
	TimeZone      string     `json:"time_zone"`
	Theme         string     `json:"theme"`
	AvatarMediaID *uuid.UUID `json:"avatar_media_id"`
	AvatarURL     *string    `json:"avatar_url"`
	// EmailManagedBy names the identity provider that owns the address; the
	// user cannot change it here while it is set.
	EmailManagedBy *string `json:"email_managed_by"`
}

// ProfileInput holds the fields a PATCH changes; nil leaves a field as it is.
type ProfileInput struct {
	Name          *string `json:"name"`
	DisplayName   *string `json:"display_name"`
	AdminLanguage *string `json:"admin_language"`
	TimeZone      *string `json:"time_zone"`
	Theme         *string `json:"theme"`
}

var avatarTypes = []string{"image/jpeg", "image/png", "image/gif", "image/webp", "image/avif"}

var languageTag = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

func (s *Store) Profile(ctx context.Context, userID uuid.UUID) (Profile, error) {
	var p Profile
	var role string
	var storageKey *string
	err := s.pool.QueryRow(ctx, `SELECT u.id, u.email, u.name, u.role, u.created_at, u.updated_at,
			u.display_name, u.admin_language, u.time_zone, u.theme, u.avatar_media_id, m.storage_key, u.email_managed_by
		FROM users u LEFT JOIN media m ON m.id = u.avatar_media_id
		WHERE u.id = $1`, userID).Scan(&p.ID, &p.Email, &p.Name, &role, &p.CreatedAt, &p.UpdatedAt,
		&p.DisplayName, &p.AdminLanguage, &p.TimeZone, &p.Theme, &p.AvatarMediaID, &storageKey, &p.EmailManagedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, err
	}
	p.Role = Role(role)
	if storageKey != nil {
		url := "/media/" + *storageKey
		p.AvatarURL = &url
	}
	return p, nil
}

func (in *ProfileInput) clean() error {
	trim := func(v *string) {
		if v != nil {
			*v = strings.TrimSpace(*v)
		}
	}
	trim(in.Name)
	trim(in.DisplayName)
	trim(in.AdminLanguage)
	trim(in.TimeZone)
	trim(in.Theme)
	switch {
	case in.Name != nil && (*in.Name == "" || len(*in.Name) > 200):
		return ValidationError{Msg: "name is required (at most 200 characters)", Field: "name"}
	case in.DisplayName != nil && len(*in.DisplayName) > 200:
		return ValidationError{Msg: "display_name must be at most 200 characters", Field: "display_name"}
	case in.AdminLanguage != nil && *in.AdminLanguage != "" &&
		(len(*in.AdminLanguage) > 35 || !languageTag.MatchString(*in.AdminLanguage)):
		return ValidationError{Msg: "admin_language must be a language tag such as en or he", Field: "admin_language"}
	case in.TimeZone != nil && *in.TimeZone != "" && !validTimeZone(*in.TimeZone):
		return ValidationError{Msg: "time_zone must be an IANA time zone such as Europe/London", Field: "time_zone"}
	case in.Theme != nil && *in.Theme != "system" && *in.Theme != "light" && *in.Theme != "dark":
		return ValidationError{Msg: "theme must be system, light or dark", Field: "theme"}
	}
	return nil
}

// validTimeZone rejects "Local", which names the server's zone rather than one
// the user chose.
func validTimeZone(name string) bool {
	if name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// UpdateProfile changes the fields in is set and returns the saved profile.
func (s *Store) UpdateProfile(ctx context.Context, userID uuid.UUID, in ProfileInput) (Profile, error) {
	if err := in.clean(); err != nil {
		return Profile{}, err
	}
	res, err := s.pool.Exec(ctx, `UPDATE users SET name = COALESCE($2, name),
			display_name = COALESCE($3, display_name), admin_language = COALESCE($4, admin_language),
			time_zone = COALESCE($5, time_zone), theme = COALESCE($6, theme), updated_at = now()
		WHERE id = $1`, userID, in.Name, in.DisplayName, in.AdminLanguage, in.TimeZone, in.Theme)
	if err != nil {
		return Profile{}, err
	}
	if res.RowsAffected() == 0 {
		return Profile{}, ErrNotFound
	}
	return s.Profile(ctx, userID)
}

// SetAvatar makes an uploaded image the user's profile photo.
func (s *Store) SetAvatar(ctx context.Context, userID, mediaID uuid.UUID) (Profile, error) {
	var mime string
	err := s.pool.QueryRow(ctx, `SELECT mime FROM media WHERE id = $1`, mediaID).Scan(&mime)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, ValidationError{Msg: "media_id does not name an uploaded file", Field: "media_id"}
	}
	if err != nil {
		return Profile{}, err
	}
	if !slices.Contains(avatarTypes, mime) {
		return Profile{}, ValidationError{Msg: "a profile photo must be a JPEG, PNG, GIF, WebP or AVIF image", Field: "media_id"}
	}
	res, err := s.pool.Exec(ctx, `UPDATE users SET avatar_media_id = $2, updated_at = now() WHERE id = $1`, userID, mediaID)
	if db.IsForeignKeyViolation(err) {
		return Profile{}, ValidationError{Msg: "media_id does not name an uploaded file", Field: "media_id"}
	}
	if err != nil {
		return Profile{}, err
	}
	if res.RowsAffected() == 0 {
		return Profile{}, ErrNotFound
	}
	return s.Profile(ctx, userID)
}

// DeleteOwnAccount deletes the user's account after checking their password.
// Like DeleteUser it refuses to remove the last administrator.
func (s *Store) DeleteOwnAccount(ctx context.Context, userID uuid.UUID, password string) error {
	var hash *string
	err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, userID).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !verifyLoginPassword(password, hash) {
		return errWrongCurrentPassword
	}
	return s.DeleteUser(ctx, userID)
}

// ClearAvatar removes the user's profile photo. The media item stays in the library.
func (s *Store) ClearAvatar(ctx context.Context, userID uuid.UUID) (Profile, error) {
	res, err := s.pool.Exec(ctx, `UPDATE users SET avatar_media_id = NULL, updated_at = now() WHERE id = $1`, userID)
	if err != nil {
		return Profile{}, err
	}
	if res.RowsAffected() == 0 {
		return Profile{}, ErrNotFound
	}
	return s.Profile(ctx, userID)
}

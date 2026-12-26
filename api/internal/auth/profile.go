package auth

import (
	"context"
	"errors"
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
	// RoleName is what the site calls the user's role.
	RoleName      string     `json:"role_name"`
	DisplayName   string     `json:"display_name"`
	TimeZone      string     `json:"time_zone"`
	Theme         string     `json:"theme"`
	AvatarMediaID *uuid.UUID `json:"avatar_media_id"`
	// CanPublish is the effective permission: true when the user holds
	// entries:publish_any or entries:publish_own after the withdrawal rule. It
	// differs from the stored flag the users list returns.
	CanPublish bool `json:"can_publish"`
	// Capabilities are the caller's effective capabilities, so the admin shows
	// only the actions the API would allow.
	Capabilities []Capability `json:"capabilities"`
	// EditsOwnPublished is true when the caller may edit their own entry after
	// it left draft (auth.CanEditEntry), which a contributor may not.
	EditsOwnPublished bool    `json:"edits_own_published"`
	AvatarURL         *string `json:"avatar_url"`
	// EmailManagedBy names the identity provider that owns the address; the
	// user cannot change it here while it is set.
	EmailManagedBy *string `json:"email_managed_by"`
	// PasswordChangeDue is a reminder only: sign-in never depends on it.
	PasswordChangeDue bool `json:"password_change_due"`
	// PasswordChangedAt is when the password was last set, null for a person
	// without one.
	PasswordChangedAt *time.Time `json:"password_changed_at,omitempty"`
	// PasswordAgeDays is set only when PasswordChangeDue is true.
	PasswordAgeDays *int `json:"password_age_days"`
	// TwoFactorDeadline is when sign-in will start to ask this user to set up
	// two-step verification. It is set only while that time is still to come and
	// they have no second step that counts. A scoped token never gets it.
	TwoFactorDeadline *time.Time `json:"two_factor_deadline,omitempty"`
	// SessionExpiresAt is set only on GET /session for a cookie session.
	SessionExpiresAt *time.Time `json:"session_expires_at,omitempty"`
	// Impersonation is set while an administrator views the admin as this
	// user through the calling session.
	Impersonation *Impersonation `json:"impersonation"`
}

// PasswordChangeDue reports whether a password set at changedAt is older than
// everyDays at now, and its age in whole days. Zero everyDays turns the
// reminder off; a nil changedAt means the user has no password.
func PasswordChangeDue(changedAt *time.Time, everyDays int, now time.Time) (bool, int) {
	if everyDays <= 0 || changedAt == nil {
		return false, 0
	}
	age := now.Sub(*changedAt)
	if age <= time.Duration(everyDays)*24*time.Hour {
		return false, 0
	}
	return true, int(age / (24 * time.Hour))
}

// ProfileInput holds the fields a PATCH changes; nil leaves a field as it is.
type ProfileInput struct {
	Name        *string `json:"name"`
	DisplayName *string `json:"display_name"`
	TimeZone    *string `json:"time_zone"`
	Theme       *string `json:"theme"`
}

var avatarTypes = []string{"image/jpeg", "image/png", "image/gif", "image/webp", "image/avif"}

func (s *Store) Profile(ctx context.Context, userID uuid.UUID) (Profile, error) {
	var p Profile
	var storageKey *string
	var passwordChangedAt *time.Time
	var changeEveryDays int
	var now time.Time
	err := s.pool.QueryRow(ctx, `SELECT u.id, u.email, u.name, `+RoleColumn("u.role")+`, r.label, u.created_at, u.updated_at,
			u.display_name, u.time_zone, u.theme, u.avatar_media_id, m.storage_key, u.email_managed_by, NOT u.can_publish,
			CASE WHEN u.password_hash IS NULL THEN NULL ELSE u.password_changed_at END,
			COALESCE((SELECT change_every_days FROM password_policy WHERE id = true), 0), now(),
			CASE WHEN d.at > now() AND NOT `+hasSecondStep("$2")+` THEN d.at END
		FROM users u JOIN roles r ON r.key = u.role LEFT JOIN media m ON m.id = u.avatar_media_id
		LEFT JOIN two_factor_policy tp ON tp.id
		CROSS JOIN LATERAL (SELECT `+twoFactorDeadline("$2")+` AS at) d
		WHERE u.id = $1`, userID, s.passkeyRP()).Scan(&p.ID, &p.Email, &p.Name, p.ScanRole(), &p.RoleName, &p.CreatedAt, &p.UpdatedAt,
		&p.DisplayName, &p.TimeZone, &p.Theme, &p.AvatarMediaID, &storageKey, &p.EmailManagedBy, &p.PublishingWithdrawn,
		&passwordChangedAt, &changeEveryDays, &now, &p.TwoFactorDeadline)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, err
	}
	if s.totpCipher == nil {
		p.TwoFactorDeadline = nil
	}
	p.CanPublish = p.Has(CapEntriesPublishAny) || p.Has(CapEntriesPublishOwn)
	p.Capabilities = p.EffectiveCapabilities()
	p.EditsOwnPublished = p.User.EditsOwnPublished()
	p.PasswordChangedAt = passwordChangedAt
	if due, days := PasswordChangeDue(passwordChangedAt, changeEveryDays, now); due {
		p.PasswordChangeDue = true
		p.PasswordAgeDays = &days
	}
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
	trim(in.TimeZone)
	trim(in.Theme)
	switch {
	case in.Name != nil && (*in.Name == "" || len(*in.Name) > 200):
		return ValidationError{Msg: "name is required (at most 200 characters)", Field: "name"}
	case in.DisplayName != nil && len(*in.DisplayName) > 200:
		return ValidationError{Msg: "display_name must be at most 200 characters", Field: "display_name"}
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
			display_name = COALESCE($3, display_name), time_zone = COALESCE($4, time_zone),
			theme = COALESCE($5, theme), updated_at = now()
		WHERE id = $1`, userID, in.Name, in.DisplayName, in.TimeZone, in.Theme)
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

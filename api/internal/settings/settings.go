// Package settings stores typed site settings: site-wide verification tags,
// SEO defaults, address, maintenance mode, robots.txt, scheduling switch and
// analytics connection, plus a site name, tagline, description and home page
// per language. Every key is a column, so
// an unknown key is a decode error rather than a silently stored blob.
package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/cachelifetime"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/logging"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
	"gocms/api/internal/themes"
)

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

const (
	MaxSiteName     = 200
	MaxTagline      = 300
	MaxDescription  = 300
	MaxTimezone     = 64
	MaxSEOTemplate  = 500
	MaxSiteURL      = 2048
	MaxRobotsTxt    = 10000
	MaxWritingBrief = 2000
	DefaultTimezone = "UTC"

	RenderLive   = "live"
	RenderStatic = "static"

	FallbackHide    = "hide"
	FallbackDefault = "default"
)

// Settings is the admin view. DefaultLanguage is read-only here: it is the
// language served without a URL prefix, so changing it moves every URL.
type Settings struct {
	SEOTemplates           SEOTemplates     `json:"seo_templates"`
	Comments               CommentsSettings `json:"comments"`
	DefaultShareImageID    *uuid.UUID       `json:"default_share_image_id"`
	SiteIconID             *uuid.UUID       `json:"site_icon_id"`
	DefaultLanguage        string           `json:"default_language"`
	GoogleSiteVerification string           `json:"google_site_verification"`
	BingSiteVerification   string           `json:"bing_site_verification"`
	Timezone               string           `json:"timezone"`
	SiteURL                string           `json:"site_url"`
	MaintenanceMode        bool             `json:"maintenance_mode"`
	RobotsTxt              string           `json:"robots_txt"`
	ScheduledPublishing    bool             `json:"scheduled_publishing"`
	RequireApproval        bool             `json:"require_approval"`
	// WritingBrief is what the entry editor tells the people who write: voice,
	// audience, words to avoid. Public leaves it out.
	WritingBrief        string                      `json:"writing_brief"`
	RenderMode          *string                     `json:"render_mode"`
	EffectiveRenderMode string                      `json:"effective_render_mode"`
	LanguageFallback    LanguageFallback            `json:"language_fallback"`
	Languages           map[string]LanguageSettings `json:"languages"`
	AgentSettings       AgentSettings               `json:"agent_settings"`
	// AgentSettingsUnreadable is set when the stored agent settings do not
	// decode. AgentSettings is then empty, which is not what the site follows.
	AgentSettingsUnreadable bool            `json:"agent_settings_unreadable,omitempty"`
	AIPolicyDefault         AIPolicyDefault `json:"ai_policy_default"`
	// CacheLifetimeSeconds holds the saved cache lifetimes. A kind it leaves out
	// has the one in CacheLifetimeDefaultSeconds.
	CacheLifetimeSeconds        cachelifetime.Seconds `json:"cache_lifetime_seconds"`
	CacheLifetimeDefaultSeconds cachelifetime.Seconds `json:"cache_lifetime_default_seconds"`
	Theme                       ThemeSettings         `json:"theme"`
	UpdatedAt                   *time.Time            `json:"updated_at,omitempty"`
	// HomeRedirects, set by Put only, names the redirects a person manages that
	// hide a chosen homepage.
	HomeRedirects []redirects.HomeRedirect `json:"-"`
}

// CommentsSettings holds who comments are open to and the literal strings a
// submission may not contain. It is off everywhere by default.
type CommentsSettings struct {
	Enabled      bool     `json:"enabled"`
	Types        []string `json:"types"`
	BlockedWords []string `json:"blocked_words"`
}

// CommentsInput replaces the whole CommentsSettings, so all three are required.
type CommentsInput struct {
	Enabled      *bool    `json:"enabled"`
	Types        []string `json:"types"`
	BlockedWords []string `json:"blocked_words"`
}

// PublicCommentsSettings is the part of CommentsSettings a renderer may show:
// never the blocked words.
type PublicCommentsSettings struct {
	Enabled bool     `json:"enabled"`
	Types   []string `json:"types"`
}

// LanguageFallback says, per content type, what a language shows for an entry
// that has no published translation in it: FallbackHide (not found, left out
// of lists) or FallbackDefault (the default language's version).
type LanguageFallback struct {
	Post string `json:"post"`
	Page string `json:"page"`
}

// DefaultTypes lists the content types that fall back to the default language.
func (f LanguageFallback) DefaultTypes() []string {
	types := []string{}
	if f.Post == FallbackDefault {
		types = append(types, "post")
	}
	if f.Page == FallbackDefault {
		types = append(types, "page")
	}
	return types
}

// SEOTemplates holds the SEO defaults per content type and archive. Title and
// Description are the site-wide archive fallbacks: they apply to category and
// tag archives, never to posts or pages.
type SEOTemplates struct {
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Category    SEOTypeTemplates `json:"category"`
	Tag         SEOTypeTemplates `json:"tag"`
	Post        SEOTypeTemplates `json:"post"`
	Page        SEOTypeTemplates `json:"page"`
}

// SEOTypeTemplates are one type's defaults. Noindex marks every page of the
// type noindex and leaves it out of the sitemap unless an entry sets its own
// robots value.
type SEOTypeTemplates struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Noindex     bool   `json:"noindex,omitempty"`
}

// LanguageSettings.Description is the meta description of last resort for
// pages in that language that have no description of their own or from a
// template.
type LanguageSettings struct {
	SiteName    string     `json:"site_name"`
	Tagline     string     `json:"tagline"`
	Description string     `json:"description"`
	HomeEntryID *uuid.UUID `json:"home_entry_id"`
}

// OptionalUUID is a JSON uuid field that tells an omitted value from null:
// Set is true when the field was present, and ID is nil when it was null.
type OptionalUUID struct {
	Set bool
	ID  *uuid.UUID
}

// UnmarshalJSON reads null or one uuid string.
func (o *OptionalUUID) UnmarshalJSON(b []byte) error {
	o.Set = true
	o.ID = nil
	if string(b) == "null" {
		return nil
	}
	var id uuid.UUID
	if err := json.Unmarshal(b, &id); err != nil {
		return err
	}
	o.ID = &id
	return nil
}

// Input replaces all settings. Languages missing from the map lose their
// per-language values, an empty Timezone means DefaultTimezone, a nil
// ScheduledPublishing means on, a nil RenderMode follows the server's
// default render mode, and an empty language fallback means FallbackHide. UpdatedAt, when set, is the updated_at the caller
// read; the save fails with ErrStale if the settings changed since. A nil
// RequireApproval keeps the stored value, so a client that doesn't know the
// setting can't turn the approval gate off. A non-nil RefuseApprovalOff is
// returned, and nothing is saved, when RequireApproval would turn the stored
// value from on to off; the caller sets it for a request that isn't allowed to
// open the gate. A nil AgentSettings keeps the stored agent settings, so a
// client that doesn't send them can't reset them. A nil WritingBrief keeps the
// stored brief for the same reason, and so does a nil CacheLifetimeSeconds; one
// that is sent replaces all lifetimes, and a kind that is missing or nil in it
// goes back to its default. A nil Theme keeps the stored choice and options; one
// that is sent replaces the choice and the options of the themes it names. An
// omitted site icon keeps the stored one, and an explicit null clears it.
type Input struct {
	RefuseApprovalOff      error                       `json:"-"`
	SEOTemplates           SEOTemplates                `json:"seo_templates"`
	Comments               *CommentsInput              `json:"comments"`
	DefaultShareImageID    *uuid.UUID                  `json:"default_share_image_id"`
	SiteIconID             OptionalUUID                `json:"site_icon_id"`
	GoogleSiteVerification string                      `json:"google_site_verification"`
	BingSiteVerification   string                      `json:"bing_site_verification"`
	Timezone               string                      `json:"timezone"`
	SiteURL                string                      `json:"site_url"`
	MaintenanceMode        bool                        `json:"maintenance_mode"`
	RobotsTxt              string                      `json:"robots_txt"`
	ScheduledPublishing    *bool                       `json:"scheduled_publishing"`
	RequireApproval        *bool                       `json:"require_approval"`
	WritingBrief           *string                     `json:"writing_brief"`
	RenderMode             *string                     `json:"render_mode"`
	LanguageFallback       LanguageFallback            `json:"language_fallback"`
	Languages              map[string]LanguageSettings `json:"languages"`
	AgentSettings          *AgentSettings              `json:"agent_settings"`
	CacheLifetimeSeconds   map[cachelifetime.Kind]*int `json:"cache_lifetime_seconds"`
	Theme                  *ThemeSettings              `json:"theme"`
	UpdatedAt              *time.Time                  `json:"updated_at"`
}

// ErrStale refuses a save made against settings that changed after they were read.
var ErrStale = db.Conflict("settings changed since they were read; reload them and save again")

// ErrBusy refuses a save that waited too long for another write. Nothing was
// saved, and the same save can be sent again.
var ErrBusy = db.Conflict("the settings are not saved: another write holds what they need")

// saveLockTimeout bounds how long Put waits for a lock, because entry and term
// writes that start meanwhile wait behind it.
const saveLockTimeout = 2 * time.Second

// Public is what the renderer and the front door need. Home is set only when
// the chosen entry is published. DefaultShareImage is the site path of the
// share image, set only while that media item is live.
type Public struct {
	SEOTemplates           SEOTemplates              `json:"seo_templates"`
	Comments               PublicCommentsSettings    `json:"comments"`
	Analytics              *PublicAnalytics          `json:"analytics"`
	DefaultShareImage      string                    `json:"default_share_image,omitempty"`
	SiteIcon               *PublicImage              `json:"site_icon,omitempty"`
	GoogleSiteVerification string                    `json:"google_site_verification,omitempty"`
	BingSiteVerification   string                    `json:"bing_site_verification,omitempty"`
	SiteURL                string                    `json:"site_url,omitempty"`
	MaintenanceMode        bool                      `json:"maintenance_mode,omitempty"`
	RobotsTxt              string                    `json:"robots_txt,omitempty"`
	RenderMode             string                    `json:"-"`
	LanguageFallback       LanguageFallback          `json:"language_fallback"`
	Languages              map[string]PublicLanguage `json:"languages"`
	AgentSettings          *AgentSettings            `json:"agent_settings,omitempty"`
	// AgentSettingsUnreadable tells the renderer that settings are stored but
	// do not decode, so it must not take AgentSettings as unset.
	AgentSettingsUnreadable bool `json:"agent_settings_unreadable,omitempty"`
	// Theme is nil while no theme is chosen: the renderer then follows its own
	// SITE_THEME.
	Theme *PublicTheme `json:"theme,omitempty"`
	// AIPolicyDefault is what a policy switch follows while AgentSettings
	// leaves it unset. The renderer reads its own SITE_AI_* variables.
	AIPolicyDefault AIPolicyDefault `json:"-"`
	// CacheLifetimes, LanguageRoots (the home address of every active language)
	// and CDNPurgeOff are for the front door's cache headers.
	CacheLifetimes cachelifetime.Seconds `json:"-"`
	LanguageRoots  []string              `json:"-"`
	CDNPurgeOff    bool                  `json:"-"`
}

type PublicLanguage struct {
	SiteName    string   `json:"site_name,omitempty"`
	Tagline     string   `json:"tagline,omitempty"`
	Description string   `json:"description,omitempty"`
	Home        *HomeRef `json:"home,omitempty"`
}

type HomeRef struct {
	Type string `json:"type"`
	Slug string `json:"slug"`
}

// IsHomepage reports whether the published entry with this type, language and
// slug is the one its language's settings choose as homepage.
func (p Public) IsHomepage(typ, lang, slug string) bool {
	home := p.Languages[lang].Home
	return home != nil && *home == HomeRef{Type: typ, Slug: slug}
}

var (
	googleRe              = regexp.MustCompile(`^[A-Za-z0-9_-]{20,100}$`)
	bingRe                = regexp.MustCompile(`^[0-9A-Fa-f]{32}$`)
	langRe                = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	fieldRe               = regexp.MustCompile(`unknown field "([^"]*)"`)
	seoTemplateVariableRe = regexp.MustCompile(`%[a-z_]+%`)

	allowedSEOTemplateVariables = []string{"%title%", "%description%", "%site%"}
)

// DecodeInput parses a PUT body, rejecting any key that is not a setting.
func DecodeInput(r io.Reader) (Input, error) {
	var in Input
	raw, err := io.ReadAll(r)
	if err != nil {
		return in, ValidationError{Msg: "invalid JSON body"}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		if m := fieldRe.FindStringSubmatch(err.Error()); m != nil {
			return in, ValidationError{Msg: fmt.Sprintf("unknown setting %q", m[1]), Field: m[1]}
		}
		return in, ValidationError{Msg: "invalid JSON body"}
	}
	if _, err := dec.Token(); err != io.EOF {
		return in, ValidationError{Msg: "invalid JSON body"}
	}
	if err := rejectAgentNulls(raw); err != nil {
		return in, err
	}
	return in, nil
}

func (in *Input) normalize() error {
	in.GoogleSiteVerification = strings.TrimSpace(in.GoogleSiteVerification)
	in.BingSiteVerification = strings.TrimSpace(in.BingSiteVerification)
	if in.GoogleSiteVerification != "" && !googleRe.MatchString(in.GoogleSiteVerification) {
		return ValidationError{Msg: "google_site_verification must be the content value of the Google meta tag", Field: "google_site_verification"}
	}
	if in.BingSiteVerification != "" && !bingRe.MatchString(in.BingSiteVerification) {
		return ValidationError{Msg: "bing_site_verification must be the 32-character msvalidate.01 value", Field: "bing_site_verification"}
	}
	in.Timezone = strings.TrimSpace(in.Timezone)
	if in.Timezone == "" {
		in.Timezone = DefaultTimezone
	}
	if err := checkTimezone(in.Timezone); err != nil {
		return err
	}
	if err := checkSEOTemplates(in.SEOTemplates); err != nil {
		return err
	}
	siteURL, err := normalSiteURL(in.SiteURL)
	if err != nil {
		return err
	}
	in.SiteURL = siteURL
	if err := checkLines(in.RobotsTxt, MaxRobotsTxt, "robots_txt"); err != nil {
		return err
	}
	if in.WritingBrief != nil {
		in.WritingBrief = new(strings.TrimSpace(*in.WritingBrief))
		if err := checkLines(*in.WritingBrief, MaxWritingBrief, "writing_brief"); err != nil {
			return err
		}
	}
	if in.ScheduledPublishing == nil {
		on := true
		in.ScheduledPublishing = &on
	}
	if in.RenderMode != nil && *in.RenderMode != RenderLive && *in.RenderMode != RenderStatic {
		return ValidationError{Msg: "render_mode must be live or static", Field: "render_mode"}
	}
	for _, rule := range []struct {
		field string
		value *string
	}{{"language_fallback.post", &in.LanguageFallback.Post}, {"language_fallback.page", &in.LanguageFallback.Page}} {
		if *rule.value == "" {
			*rule.value = FallbackHide
		}
		if *rule.value != FallbackHide && *rule.value != FallbackDefault {
			return ValidationError{Msg: rule.field + " must be hide or default", Field: rule.field}
		}
	}
	for lang, ls := range in.Languages {
		if !langRe.MatchString(lang) {
			return ValidationError{Msg: fmt.Sprintf("unknown language %q", lang), Field: "languages"}
		}
		ls.SiteName = strings.TrimSpace(ls.SiteName)
		ls.Tagline = strings.TrimSpace(ls.Tagline)
		ls.Description = strings.TrimSpace(ls.Description)
		if err := checkText(ls.SiteName, MaxSiteName, "site_name"); err != nil {
			return err
		}
		if err := checkText(ls.Tagline, MaxTagline, "tagline"); err != nil {
			return err
		}
		if err := checkText(ls.Description, MaxDescription, "description"); err != nil {
			return err
		}
		in.Languages[lang] = ls
	}
	for _, kind := range slices.Sorted(maps.Keys(in.CacheLifetimeSeconds)) {
		seconds := in.CacheLifetimeSeconds[kind]
		if err := cachelifetime.Check(kind, deref(seconds)); err != nil {
			field := "cache_lifetime_seconds." + string(kind)
			return ValidationError{Msg: field + ": " + err.Error(), Field: field}
		}
		if seconds == nil {
			delete(in.CacheLifetimeSeconds, kind)
		}
	}
	if in.Theme != nil {
		if err := in.Theme.normalize(); err != nil {
			return err
		}
	}
	if in.AgentSettings != nil {
		return in.AgentSettings.normalize()
	}
	return nil
}

func checkSEOTemplates(t SEOTemplates) error {
	templates := []struct {
		field string
		value string
	}{
		{"seo_templates.title", t.Title},
		{"seo_templates.description", t.Description},
		{"seo_templates.category.title", t.Category.Title},
		{"seo_templates.category.description", t.Category.Description},
		{"seo_templates.tag.title", t.Tag.Title},
		{"seo_templates.tag.description", t.Tag.Description},
		{"seo_templates.post.title", t.Post.Title},
		{"seo_templates.post.description", t.Post.Description},
		{"seo_templates.page.title", t.Page.Title},
		{"seo_templates.page.description", t.Page.Description},
	}
	for _, template := range templates {
		if err := checkText(template.value, MaxSEOTemplate, template.field); err != nil {
			return err
		}
		for _, variable := range seoTemplateVariableRe.FindAllString(template.value, -1) {
			if !slices.Contains(allowedSEOTemplateVariables, variable) {
				return ValidationError{
					Msg:   fmt.Sprintf("%s contains unknown template variable %q (allowed: %s)", template.field, variable, strings.Join(allowedSEOTemplateVariables, ", ")),
					Field: template.field,
				}
			}
		}
	}
	return nil
}

// normalSiteURL accepts an empty value or an absolute http(s) origin, and
// returns the origin without a trailing slash.
func normalSiteURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	invalid := ValidationError{Msg: "site_url must be an http or https origin such as https://example.com", Field: "site_url"}
	if len(raw) > MaxSiteURL {
		return "", invalid
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return "", invalid
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", invalid
		}
	}
	return u.Scheme + "://" + u.Host, nil
}

// checkLines is checkText for a text of several lines: it allows line breaks
// and tabs, and no other control characters.
func checkLines(s string, limit int, field string) error {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit {
		return ValidationError{Msg: fmt.Sprintf("%s must be at most %d characters", field, limit), Field: field}
	}
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) >= 0 {
		return ValidationError{Msg: field + " must not contain control characters other than line breaks and tabs", Field: field}
	}
	return nil
}

// checkTimezone accepts IANA zone names only; time.LoadLocation alone would
// also take "Local", which means whatever zone the server runs in.
func checkTimezone(name string) error {
	if len(name) > MaxTimezone || name == "Local" {
		return ValidationError{Msg: "timezone must be an IANA time zone name such as Europe/Berlin", Field: "timezone"}
	}
	if _, err := time.LoadLocation(name); err != nil {
		return ValidationError{Msg: "timezone must be an IANA time zone name such as Europe/Berlin", Field: "timezone"}
	}
	return nil
}

func checkText(s string, limit int, field string) error {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit {
		return ValidationError{Msg: fmt.Sprintf("%s must be at most %d characters", field, limit), Field: field}
	}
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return ValidationError{Msg: field + " must not contain control characters", Field: field}
	}
	return nil
}

type Store struct {
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
	model  *model.Model
	// agentSettingsWarned, cacheLifetimesWarned and themeMissingWarned keep a
	// value the server cannot use from logging on every read.
	agentSettingsWarned  sync.Once
	cacheLifetimesWarned sync.Once
	themeMissingWarned   sync.Once
	// DefaultRenderMode applies while render_mode has never been saved; empty
	// means RenderLive.
	DefaultRenderMode string
	// StaticBuilds reports that the static publisher is configured. Without it
	// render_mode static is refused, and a stored static reads as live.
	StaticBuilds bool
	// AIPolicyDefault is the policy the renderer applies to a switch that
	// agent_settings does not store, from SITE_AI_SEARCH, SITE_AI_INPUT and SITE_AI_TRAIN.
	AIPolicyDefault AIPolicyDefault
	// PageTTL is PAGE_CACHE_TTL, which page kinds without a saved lifetime
	// follow; zero when the server does not set it.
	PageTTL time.Duration
	// CDNTest sends a harmless purge with the configured CDN credentials; nil
	// means CDN purging is not configured.
	CDNTest func(context.Context) error
}

// PublicImage is a media image the renderer can resize, with the file version
// that cache-busts a replacement.
type PublicImage struct {
	URL     string `json:"url"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Version string `json:"version,omitempty"`
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify), model: content.DeclaredModel()}
}

// WithModel makes the public home pages follow the model a test or the server
// gave its content store.
func (s *Store) WithModel(m *model.Model) *Store {
	s.model = m
	return s
}

func (s *Store) Get(ctx context.Context) (Settings, error) {
	out, err := get(ctx, s.pool)
	out.EffectiveRenderMode = s.renderMode(out.RenderMode)
	out.AIPolicyDefault = s.AIPolicyDefault
	out.CacheLifetimeDefaultSeconds = cachelifetime.Defaults(s.PageTTL)
	return out, err
}

// renderMode resolves a stored render_mode (nil when never saved) to the mode
// the site runs in.
func (s *Store) renderMode(stored *string) string {
	mode := s.DefaultRenderMode
	if stored != nil {
		mode = *stored
	}
	if mode == RenderStatic && s.StaticBuilds {
		return RenderStatic
	}
	return RenderLive
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func get(ctx context.Context, q querier) (Settings, error) {
	out := Settings{Languages: map[string]LanguageSettings{}}
	var google, bing *string
	var rawAgents, rawLifetimes, rawComments []byte
	var themeOptions map[string]map[string]string
	err := q.QueryRow(ctx, `SELECT
			COALESCE((SELECT code FROM languages WHERE is_default), ''),
			s.google_site_verification, s.bing_site_verification, COALESCE(s.timezone, $1),
			COALESCE(s.seo_title_template, ''), COALESCE(s.seo_description_template, ''),
			COALESCE(s.seo_category_title_template, ''), COALESCE(s.seo_category_description_template, ''),
			COALESCE(s.seo_tag_title_template, ''), COALESCE(s.seo_tag_description_template, ''),
			COALESCE(s.seo_post_title_template, ''), COALESCE(s.seo_post_description_template, ''),
			COALESCE(s.seo_page_title_template, ''), COALESCE(s.seo_page_description_template, ''),
			COALESCE(s.seo_category_noindex, false), COALESCE(s.seo_tag_noindex, false),
			COALESCE(s.seo_post_noindex, false), COALESCE(s.seo_page_noindex, false),
			s.seo_share_image_id, s.site_icon_id,
			COALESCE(s.site_url, ''), COALESCE(s.maintenance_mode, false), COALESCE(s.robots_txt, ''),
			COALESCE(s.scheduled_publishing, true), COALESCE(s.require_approval, false), COALESCE(s.writing_brief, ''), s.render_mode,
			COALESCE(s.post_language_fallback, $2), COALESCE(s.page_language_fallback, $2),
			COALESCE(s.agent_settings, '{}'), COALESCE(s.cache_lifetime_seconds, '{}'), COALESCE(s.comments, '{}'), s.updated_at,
			s.theme, `+storedThemeOptions+`
		FROM (SELECT 1) one LEFT JOIN site_settings s ON true`, DefaultTimezone, FallbackHide).
		Scan(&out.DefaultLanguage, &google, &bing, &out.Timezone,
			&out.SEOTemplates.Title, &out.SEOTemplates.Description,
			&out.SEOTemplates.Category.Title, &out.SEOTemplates.Category.Description,
			&out.SEOTemplates.Tag.Title, &out.SEOTemplates.Tag.Description,
			&out.SEOTemplates.Post.Title, &out.SEOTemplates.Post.Description,
			&out.SEOTemplates.Page.Title, &out.SEOTemplates.Page.Description,
			&out.SEOTemplates.Category.Noindex, &out.SEOTemplates.Tag.Noindex,
			&out.SEOTemplates.Post.Noindex, &out.SEOTemplates.Page.Noindex,
			&out.DefaultShareImageID, &out.SiteIconID,
			&out.SiteURL, &out.MaintenanceMode, &out.RobotsTxt, &out.ScheduledPublishing, &out.RequireApproval, &out.WritingBrief, &out.RenderMode,
			&out.LanguageFallback.Post, &out.LanguageFallback.Page, &rawAgents, &rawLifetimes, &rawComments, &out.UpdatedAt,
			&out.Theme.Key, &themeOptions)
	if err != nil {
		return out, err
	}
	out.Theme.Options = map[string]map[string]string{}
	for _, key := range themeKeys() {
		if values := declaredOptions(key, themeOptions[key]); len(values) > 0 {
			out.Theme.Options[key] = values
		}
	}
	// Failing here would also block the save that replaces the value.
	if out.AgentSettings, err = decodeAgentSettings(rawAgents); err != nil {
		out.AgentSettings.AICrawlers = map[string]string{}
		out.AgentSettingsUnreadable = true
	}
	// The same holds here; Public logs what cannot be read.
	out.CacheLifetimeSeconds, _ = cachelifetime.Decode(rawLifetimes)
	out.Comments = decodeComments(rawComments)
	out.GoogleSiteVerification = deref(google)
	out.BingSiteVerification = deref(bing)
	rows, err := q.Query(ctx, `SELECT lang, site_name, tagline, description, home_entry_id FROM site_language_settings ORDER BY lang`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var lang string
		var ls LanguageSettings
		if err := rows.Scan(&lang, &ls.SiteName, &ls.Tagline, &ls.Description, &ls.HomeEntryID); err != nil {
			return out, err
		}
		out.Languages[lang] = ls
	}
	return out, rows.Err()
}

// decodeComments reads the stored object. Anything missing takes the default:
// off, no types and no blocked words.
func decodeComments(raw []byte) CommentsSettings {
	out := CommentsSettings{Types: []string{}, BlockedWords: []string{}}
	if len(raw) != 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out.Types == nil {
		out.Types = []string{}
	}
	if out.BlockedWords == nil {
		out.BlockedWords = []string{}
	}
	return out
}

// checkComments validates the comment settings against the declared content
// model. Only types with public pages can take comments.
func (s *Store) checkComments(in *CommentsInput) error {
	if in == nil {
		return nil
	}
	switch {
	case in.Enabled == nil:
		return ValidationError{Msg: "comments.enabled is required", Field: "comments.enabled"}
	case in.Types == nil:
		return ValidationError{Msg: "comments.types is required", Field: "comments.types"}
	case in.BlockedWords == nil:
		return ValidationError{Msg: "comments.blocked_words is required", Field: "comments.blocked_words"}
	}
	pageTypes := map[string]bool{}
	for _, typ := range s.model.PageTypeKeys() {
		pageTypes[typ] = true
	}
	seen := map[string]bool{}
	for _, typ := range in.Types {
		if !pageTypes[typ] || seen[typ] {
			return ValidationError{Msg: "comments.types holds only declared types with public pages, once each", Field: "comments.types"}
		}
		seen[typ] = true
	}
	if len(in.BlockedWords) > 1000 {
		return ValidationError{Msg: "comments.blocked_words may contain at most 1000 strings", Field: "comments.blocked_words"}
	}
	for _, word := range in.BlockedWords {
		if !utf8.ValidString(word) || utf8.RuneCountInString(word) < 1 || utf8.RuneCountInString(word) > 80 || strings.IndexFunc(word, unicode.IsControl) >= 0 {
			return ValidationError{Msg: "comments.blocked_words holds strings of 1 to 80 characters", Field: "comments.blocked_words"}
		}
	}
	return nil
}

// deref returns the value v points to, or the zero value for nil.
func deref[T any](v *T) T {
	if v == nil {
		var zero T
		return zero
	}
	return *v
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Put replaces all settings and records the site-wide publish tag in the same
// transaction: the site name and verification tags appear on every page, so
// every page is republished. A change of the effective render mode is logged
// with the actor who made it. A redirect that an entry or term move left at the
// root of a language whose chosen homepage is published is removed. It is
// ErrBusy when another write, such as a long import, keeps what it needs locked.
func (s *Store) Put(ctx context.Context, actor uuid.UUID, in Input) (Settings, error) {
	if err := in.normalize(); err != nil {
		return Settings{}, err
	}
	if err := s.checkComments(in.Comments); err != nil {
		return Settings{}, err
	}
	if in.RenderMode != nil && *in.RenderMode == RenderStatic && !s.StaticBuilds {
		return Settings{}, ValidationError{Msg: "render_mode static needs the static publisher: add static to PUBLISHERS", Field: "render_mode"}
	}
	var modeBefore string
	after, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Settings, error) {
		if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, saveLockTimeout.String()); err != nil {
			return Settings{}, err
		}
		if err := redirects.LockHomepagesTx(ctx, tx); err != nil {
			return Settings{}, err
		}
		var err error
		if modeBefore, err = s.lockedRenderMode(ctx, tx); err != nil {
			return Settings{}, err
		}
		if err := checkUnchanged(ctx, tx, in.UpdatedAt); err != nil {
			return Settings{}, err
		}
		if err := checkApprovalOff(ctx, tx, in); err != nil {
			return Settings{}, err
		}
		if err := checkShareImage(ctx, tx, in.DefaultShareImageID); err != nil {
			return Settings{}, err
		}
		if err := checkSiteIcon(ctx, tx, in.SiteIconID.ID); err != nil {
			return Settings{}, err
		}
		var agents *string
		if in.AgentSettings != nil {
			b, err := json.Marshal(in.AgentSettings)
			if err != nil {
				return Settings{}, err
			}
			agents = new(string(b))
		}
		var commentsJSON *string
		if in.Comments != nil {
			b, err := json.Marshal(in.Comments)
			if err != nil {
				return Settings{}, err
			}
			commentsJSON = new(string(b))
		}
		var lifetimes *string
		if in.CacheLifetimeSeconds != nil {
			b, err := json.Marshal(in.CacheLifetimeSeconds)
			if err != nil {
				return Settings{}, err
			}
			lifetimes = new(string(b))
		}
		t := in.SEOTemplates
		if _, err := tx.Exec(ctx, `INSERT INTO site_settings (id, google_site_verification, bing_site_verification, timezone,
				seo_title_template, seo_description_template, seo_category_title_template, seo_category_description_template,
				seo_tag_title_template, seo_tag_description_template,
				seo_post_title_template, seo_post_description_template, seo_page_title_template, seo_page_description_template,
				seo_category_noindex, seo_tag_noindex, seo_post_noindex, seo_page_noindex, seo_share_image_id, site_icon_id,
				site_url, maintenance_mode, robots_txt, scheduled_publishing, render_mode,
				post_language_fallback, page_language_fallback, require_approval, agent_settings, writing_brief,
				cache_lifetime_seconds, comments)
			VALUES (true, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $31, $19, $20, $21, $22, $23, $24, $25,
				coalesce($26, false), coalesce($27::jsonb, '{}'), coalesce($28, ''), coalesce($29::jsonb, '{}'), coalesce($30::jsonb, '{"enabled": false, "types": [], "blocked_words": []}'))
			ON CONFLICT (id) DO UPDATE SET google_site_verification = EXCLUDED.google_site_verification,
				bing_site_verification = EXCLUDED.bing_site_verification, timezone = EXCLUDED.timezone,
				seo_title_template = EXCLUDED.seo_title_template, seo_description_template = EXCLUDED.seo_description_template,
				seo_category_title_template = EXCLUDED.seo_category_title_template,
				seo_category_description_template = EXCLUDED.seo_category_description_template,
				seo_tag_title_template = EXCLUDED.seo_tag_title_template,
				seo_tag_description_template = EXCLUDED.seo_tag_description_template,
				seo_post_title_template = EXCLUDED.seo_post_title_template,
				seo_post_description_template = EXCLUDED.seo_post_description_template,
				seo_page_title_template = EXCLUDED.seo_page_title_template,
				seo_page_description_template = EXCLUDED.seo_page_description_template,
				seo_category_noindex = EXCLUDED.seo_category_noindex, seo_tag_noindex = EXCLUDED.seo_tag_noindex,
				seo_post_noindex = EXCLUDED.seo_post_noindex, seo_page_noindex = EXCLUDED.seo_page_noindex,
				seo_share_image_id = EXCLUDED.seo_share_image_id, site_icon_id = CASE WHEN $32 THEN EXCLUDED.site_icon_id ELSE site_settings.site_icon_id END,
				site_url = EXCLUDED.site_url, maintenance_mode = EXCLUDED.maintenance_mode,
				robots_txt = EXCLUDED.robots_txt, scheduled_publishing = EXCLUDED.scheduled_publishing,
				render_mode = EXCLUDED.render_mode, post_language_fallback = EXCLUDED.post_language_fallback,
				page_language_fallback = EXCLUDED.page_language_fallback,
				require_approval = coalesce($26, site_settings.require_approval),
				agent_settings = coalesce($27::jsonb, site_settings.agent_settings),
				writing_brief = coalesce($28, site_settings.writing_brief),
				cache_lifetime_seconds = coalesce($29::jsonb, site_settings.cache_lifetime_seconds),
				comments = coalesce($30::jsonb, site_settings.comments), updated_at = now()`,
			nullable(in.GoogleSiteVerification), nullable(in.BingSiteVerification), in.Timezone,
			t.Title, t.Description, t.Category.Title, t.Category.Description, t.Tag.Title, t.Tag.Description,
			t.Post.Title, t.Post.Description, t.Page.Title, t.Page.Description,
			t.Category.Noindex, t.Tag.Noindex, t.Post.Noindex, t.Page.Noindex, in.DefaultShareImageID,
			in.SiteURL, in.MaintenanceMode, in.RobotsTxt, *in.ScheduledPublishing, in.RenderMode,
			in.LanguageFallback.Post, in.LanguageFallback.Page, in.RequireApproval, agents, in.WritingBrief, lifetimes, commentsJSON, in.SiteIconID.ID, in.SiteIconID.Set); err != nil {
			return Settings{}, mapErr(err, "home_entry_id")
		}
		if in.Theme != nil {
			if err := putTheme(ctx, tx, *in.Theme); err != nil {
				return Settings{}, err
			}
			// A theme also decides the styles the admin lists; those listeners
			// cannot wait for the debounced publish.
			if err := deploy.ReloadSettingsTx(ctx, tx); err != nil {
				return Settings{}, err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM site_language_settings`); err != nil {
			return Settings{}, err
		}
		for lang, ls := range in.Languages {
			if _, err := tx.Exec(ctx, `INSERT INTO site_language_settings (lang, site_name, tagline, description, home_entry_id)
				VALUES ($1, $2, $3, $4, $5)`, lang, ls.SiteName, ls.Tagline, ls.Description, ls.HomeEntryID); err != nil {
				return Settings{}, mapErr(err, "languages."+lang+".home_entry_id")
			}
		}
		if _, err := redirects.DropHomeRedirectsTx(ctx, tx, s.model); err != nil {
			return Settings{}, err
		}
		after, err := get(ctx, tx)
		if err != nil {
			return Settings{}, err
		}
		if after.HomeRedirects, err = redirects.HomeRedirectsTx(ctx, tx); err != nil {
			return Settings{}, err
		}
		change := deploy.ChangeFor(ctx, "Updated site settings")
		change.ActorID = &actor
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, change); err != nil {
			return Settings{}, fmt.Errorf("queue publish: %w", err)
		}
		return after, nil
	})
	if db.IsLockTimeout(err) || db.IsDeadlock(err) {
		return Settings{}, ErrBusy
	}
	if err != nil {
		return Settings{}, err
	}
	after.EffectiveRenderMode = s.renderMode(after.RenderMode)
	after.AIPolicyDefault = s.AIPolicyDefault
	after.CacheLifetimeDefaultSeconds = cachelifetime.Defaults(s.PageTTL)
	if after.EffectiveRenderMode != modeBefore {
		logging.FromContext(ctx).InfoContext(ctx, "render mode changed", "event", "settings.render_mode_changed",
			"from", modeBefore, "to", after.EffectiveRenderMode, "actor_id", actor)
	}
	return after, nil
}

// checkApprovalOff returns in.RefuseApprovalOff when in turns require_approval
// from on to off. It reads the row lockedRenderMode locked, so a concurrent
// save can't turn the setting on between the check and the write.
func checkApprovalOff(ctx context.Context, tx pgx.Tx, in Input) error {
	if in.RefuseApprovalOff == nil || in.RequireApproval == nil || *in.RequireApproval {
		return nil
	}
	var on bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(require_approval, false) FROM site_settings`).Scan(&on); err != nil {
		return err
	}
	if on {
		return in.RefuseApprovalOff
	}
	return nil
}

// lockedRenderMode creates the settings row if it is missing and locks it, so
// the mode it returns is the one this save replaces even when saves race. A
// new row has the zero time, which checkUnchanged takes for never saved.
func (s *Store) lockedRenderMode(ctx context.Context, tx pgx.Tx) (string, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO site_settings (id, updated_at) VALUES (true, '0001-01-01T00:00:00Z') ON CONFLICT (id) DO NOTHING`); err != nil {
		return "", err
	}
	var stored *string
	if err := tx.QueryRow(ctx, `SELECT render_mode FROM site_settings FOR UPDATE`).Scan(&stored); err != nil {
		return "", err
	}
	return s.renderMode(stored), nil
}

// SetMaintenanceTx turns maintenance mode on or off in the caller's
// transaction. The "site" tag republishes and purges every page, so it also
// serves after a database restore changed the whole site.
func (s *Store) SetMaintenanceTx(ctx context.Context, tx pgx.Tx, on bool) error {
	if _, err := tx.Exec(ctx, `INSERT INTO site_settings (id, maintenance_mode) VALUES (true, $1)
		ON CONFLICT (id) DO UPDATE SET maintenance_mode = $1, updated_at = now()`, on); err != nil {
		return err
	}
	summary := "Turned maintenance mode off"
	if on {
		summary = "Turned maintenance mode on"
	}
	if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, deploy.ChangeFor(ctx, summary)); err != nil {
		return fmt.Errorf("queue publish: %w", err)
	}
	return nil
}

// RenderMode reads the effective render mode.
func (s *Store) RenderMode(ctx context.Context) (string, error) {
	return s.RenderModeFrom(ctx, s.pool)
}

// RenderModeFrom is RenderMode through q, for a caller that is in a transaction.
func (s *Store) RenderModeFrom(ctx context.Context, q deploy.RowQuerier) (string, error) {
	var stored *string
	err := q.QueryRow(ctx, `SELECT render_mode FROM site_settings`).Scan(&stored)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	return s.renderMode(stored), nil
}

// checkUnchanged locks the settings row so two saves made against the same
// read cannot both pass, then compares its updated_at with the one the caller
// read. A nil read skips the check; the zero time stands for settings that were
// never saved.
func checkUnchanged(ctx context.Context, tx pgx.Tx, read *time.Time) error {
	if read == nil {
		return nil
	}
	var current time.Time
	err := tx.QueryRow(ctx, `SELECT updated_at FROM site_settings FOR UPDATE`).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	if !current.Equal(*read) {
		return ErrStale
	}
	return nil
}

// Public reads the renderer's view in one round trip.
func (s *Store) Public(ctx context.Context) (Public, error) {
	out := Public{Languages: map[string]PublicLanguage{}}
	var google, bing *string
	var shareKey, renderMode, iconKey, iconSHA *string
	var iconWidth, iconHeight *int
	var analyticsProvider, analyticsSiteID, theme *string
	var themeOptions map[string]any
	var rawAgents, rawLifetimes, rawComments []byte
	t := &out.SEOTemplates
	err := s.pool.QueryRow(ctx, `SELECT s.google_site_verification, s.bing_site_verification,
			s.seo_title_template, s.seo_description_template, s.seo_category_title_template, s.seo_category_description_template,
			s.seo_tag_title_template, s.seo_tag_description_template,
			s.seo_post_title_template, s.seo_post_description_template, s.seo_page_title_template, s.seo_page_description_template,
			s.seo_category_noindex, s.seo_tag_noindex, s.seo_post_noindex, s.seo_page_noindex, m.storage_key,
			mi.storage_key, mi.width, mi.height, left(mi.sha256, 8),
			s.site_url, s.maintenance_mode, s.robots_txt, s.render_mode,
			s.post_language_fallback, s.page_language_fallback,
			s.analytics_provider, s.analytics_site_id, s.agent_settings, s.cache_lifetime_seconds, s.comments, NOT s.cdn_purge_enabled,
			s.theme, `+publicThemeOptions+`
		FROM site_settings s
		LEFT JOIN media m ON m.id = s.seo_share_image_id AND m.status = 'live'
		LEFT JOIN media mi ON mi.id = s.site_icon_id AND mi.status = 'live'`, themeKeys(), themes.Fallback).Scan(&google, &bing,
		&t.Title, &t.Description, &t.Category.Title, &t.Category.Description, &t.Tag.Title, &t.Tag.Description,
		&t.Post.Title, &t.Post.Description, &t.Page.Title, &t.Page.Description,
		&t.Category.Noindex, &t.Tag.Noindex, &t.Post.Noindex, &t.Page.Noindex, &shareKey,
		&iconKey, &iconWidth, &iconHeight, &iconSHA,
		&out.SiteURL, &out.MaintenanceMode, &out.RobotsTxt, &renderMode,
		&out.LanguageFallback.Post, &out.LanguageFallback.Page,
		&analyticsProvider, &analyticsSiteID, &rawAgents, &rawLifetimes, &rawComments, &out.CDNPurgeOff, &theme, &themeOptions)
	if errors.Is(err, pgx.ErrNoRows) {
		out.LanguageFallback = LanguageFallback{Post: FallbackHide, Page: FallbackHide}
		out.AgentSettings = &AgentSettings{AICrawlers: map[string]string{}}
	} else if err != nil {
		return out, err
	} else {
		agents, err := decodeAgentSettings(rawAgents)
		if err != nil {
			out.AgentSettingsUnreadable = true
			s.agentSettingsWarned.Do(func() {
				logging.FromContext(ctx).WarnContext(ctx, "stored agent settings unreadable", "event", "settings.agent_settings_invalid", "err", err)
			})
		} else {
			out.AgentSettings = &agents
		}
		comments := decodeComments(rawComments)
		out.Comments = PublicCommentsSettings{Enabled: comments.Enabled, Types: comments.Types}
		if out.CacheLifetimes, err = cachelifetime.Decode(rawLifetimes); err != nil {
			s.cacheLifetimesWarned.Do(func() {
				logging.FromContext(ctx).WarnContext(ctx, "stored cache lifetimes unreadable; those kinds use their default",
					"event", "settings.cache_lifetimes_invalid", "err", err)
			})
		}
	}
	if out.Comments.Types == nil {
		out.Comments.Types = []string{}
	}
	out.Theme = s.publicTheme(ctx, theme, themeOptions)
	out.RenderMode = s.renderMode(renderMode)
	out.AIPolicyDefault = s.AIPolicyDefault
	out.GoogleSiteVerification = deref(google)
	out.BingSiteVerification = deref(bing)
	if shareKey != nil {
		out.DefaultShareImage = "/media/" + *shareKey
	}
	if iconKey != nil && iconWidth != nil && iconHeight != nil {
		out.SiteIcon = &PublicImage{URL: "/media/" + *iconKey, Width: *iconWidth, Height: *iconHeight, Version: deref(iconSHA)}
	}
	if analyticsProvider != nil && analyticsSiteID != nil {
		out.Analytics = &PublicAnalytics{Provider: *analyticsProvider, SiteID: *analyticsSiteID}
	}
	// The site, its export and every index take the home page from here, so an
	// entry that has no page is left out like an unpublished one.
	rows, err := s.pool.Query(ctx, `SELECT l.code, l.url_prefix, l.is_default, s.lang IS NOT NULL,
			COALESCE(s.site_name, ''), COALESCE(s.tagline, ''), COALESCE(s.description, ''), e.type, e.slug
		FROM languages l
		LEFT JOIN site_language_settings s ON s.lang = l.code
		LEFT JOIN entries e ON e.id = s.home_entry_id AND e.lang = s.lang AND e.status = 'published' AND e.type = ANY($1)
		WHERE l.active ORDER BY l.code`,
		s.model.PageTypeKeys())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var lang redirects.Language
		var pl PublicLanguage
		var stored bool
		var typ, slug *string
		if err := rows.Scan(&lang.Code, &lang.URLPrefix, &lang.IsDefault, &stored, &pl.SiteName, &pl.Tagline, &pl.Description, &typ, &slug); err != nil {
			return out, err
		}
		out.LanguageRoots = append(out.LanguageRoots, redirects.HomePath(lang.Code, []redirects.Language{lang}))
		if !stored {
			continue
		}
		if typ != nil && slug != nil {
			pl.Home = &HomeRef{Type: *typ, Slug: *slug}
		}
		out.Languages[lang.Code] = pl
	}
	return out, rows.Err()
}

// checkShareImage accepts no image or a live image in the media library.
func checkShareImage(ctx context.Context, tx pgx.Tx, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	var mime string
	err := tx.QueryRow(ctx, `SELECT mime FROM media WHERE id = $1 AND status = 'live' FOR SHARE`, *id).Scan(&mime)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !strings.HasPrefix(mime, "image/") {
		return ValidationError{Msg: "default_share_image_id must be an image in the media library", Field: "default_share_image_id"}
	}
	return err
}

// checkSiteIcon accepts no icon or a square PNG of at least 512 pixels in the
// media library. The media library does not accept SVG.
func checkSiteIcon(ctx context.Context, tx pgx.Tx, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	var mime string
	var width, height *int
	err := tx.QueryRow(ctx, `SELECT mime,width,height FROM media WHERE id = $1 AND status = 'live' FOR SHARE`, *id).Scan(&mime, &width, &height)
	if errors.Is(err, pgx.ErrNoRows) {
		return ValidationError{Msg: "Site icon is not in the media library", Field: "site_icon_id"}
	}
	if err == nil && mime != "image/png" {
		return ValidationError{Msg: "Site icon must be a PNG; the chosen file is not a PNG", Field: "site_icon_id"}
	}
	if err == nil && width != nil && height != nil && *width != *height {
		return ValidationError{Msg: fmt.Sprintf("Site icon must be square; the chosen file is %d × %d pixels", *width, *height), Field: "site_icon_id"}
	}
	if err == nil && width != nil && height != nil && *width < 512 {
		return ValidationError{Msg: fmt.Sprintf("Site icon must be at least 512 × 512 pixels; the chosen file is %d × %d pixels", *width, *height), Field: "site_icon_id"}
	}
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (mime != "image/png" || width == nil || height == nil || *width != *height || *width < 512) {
		return ValidationError{Msg: "site_icon_id must be a square PNG of at least 512 pixels in the media library", Field: "site_icon_id"}
	}
	return err
}

// mapErr turns constraint failures into validation errors. homeField names
// the language's home page field, since only the language row being inserted
// knows which language a rejected home entry belongs to.
func mapErr(err error, homeField string) error {
	switch {
	case db.IsForeignKeyViolation(err):
		if strings.Contains(db.Constraint(err), "home_entry") {
			return ValidationError{Msg: "home_entry_id must be an entry in the same language", Field: homeField}
		}
		return ValidationError{Msg: "unknown language", Field: "languages"}
	case db.IsCheckViolation(err):
		return ValidationError{Msg: "invalid setting value"}
	}
	return err
}

// PublicSource is implemented by Store and Cache.
type PublicSource interface {
	Public(ctx context.Context) (Public, error)
}

// Cache keeps the public settings in memory so rendering a page does not read
// them from the database. The purge listener calls Reload after every purge,
// since publishing or moving the home entry changes it too; a failed reload
// keeps the last good snapshot.
type Cache struct {
	source         PublicSource
	ReloadInterval time.Duration

	mu   sync.RWMutex
	snap Public
}

func NewCache(ctx context.Context, source PublicSource) (*Cache, error) {
	c := &Cache{source: source, ReloadInterval: time.Minute}
	return c, c.Reload(ctx)
}

// Run reloads every ReloadInterval until ctx ends, so a missed notification or
// a failed reload cannot leave maintenance mode or robots.txt stale for good.
// Reload errors keep the previous snapshot and are passed to report.
func (c *Cache) Run(ctx context.Context, report func(error)) {
	interval := c.ReloadInterval
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.Reload(ctx); err != nil && ctx.Err() == nil && report != nil {
				report(err)
			}
		}
	}
}

func (c *Cache) Reload(ctx context.Context) error {
	p, err := c.source.Public(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.snap = p
	c.mu.Unlock()
	return nil
}

func (c *Cache) Public(context.Context) (Public, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snap, nil
}

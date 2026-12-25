package httpapi

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
)

// shellCounts feeds the admin sidebar badges. AssignedToMe and OpenComments
// stay null until the CMS stores editorial assignments and comments.
type shellCounts struct {
	content.TypeCounts
	AssignedToMe *int64 `json:"assigned_to_me"`
	OpenComments *int64 `json:"open_comments"`
}

type shellSearch struct {
	Lang     string            `json:"lang"`
	Entries  []shellEntryHit   `json:"entries"`
	Media    []media.Item      `json:"media"`
	Settings []shellSettingHit `json:"settings"`
}

type shellEntryHit struct {
	ID        uuid.UUID `json:"id"`
	Type      string    `json:"type"`
	Lang      string    `json:"lang"`
	Slug      string    `json:"slug"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
}

// shellSettingHit points the command palette at one field of the settings
// screen; Key is the field's name in GET /settings.
type shellSettingHit struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

var settingFields = []shellSettingHit{
	{"site_name", "Site name"},
	{"tagline", "Tagline"},
	{"description", "Site description"},
	{"default_language", "Default language"},
	{"timezone", "Timezone"},
	{"site_url", "Site address (URL)"},
	{"maintenance_mode", "Maintenance mode"},
	{"robots_txt", "robots.txt"},
	{"writing_brief", "Writing brief"},
	{"scheduled_publishing", "Scheduled publishing"},
	{"seo_templates", "SEO title and description templates"},
	{"default_share_image_id", "Default share image"},
	{"google_site_verification", "Google site verification"},
	{"bing_site_verification", "Bing site verification"},
}

func matchSettings(q string, limit, offset int) []shellSettingHit {
	q = strings.ToLower(q)
	hits := []shellSettingHit{}
	for _, f := range settingFields {
		if strings.Contains(strings.ToLower(f.Label), q) || strings.Contains(f.Key, q) {
			hits = append(hits, f)
		}
	}
	if offset >= len(hits) {
		return []shellSettingHit{}
	}
	return hits[offset:min(offset+limit, len(hits))]
}

// ownEntriesOnly is the author filter the entry list applies: callers who
// cannot edit everyone's entries see only their own.
func ownEntriesOnly(u *auth.User) *uuid.UUID {
	if u.Has(auth.CapEntriesEditAny) {
		return nil
	}
	return &u.ID
}

func registerShellRoutes(adm fiber.Router, d Deps) {
	adm.Get("/counts", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		counts, err := d.Store.CountByType(c.Context(), c.Query("lang"), ownEntriesOnly(u))
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, shellCounts{TypeCounts: counts})
	})
	// limit and offset page each result group separately.
	adm.Get("/search", auth.Require(auth.CapEntriesRead), limitBy(newRateLimiter(d.AdminSearchRate), byUser, "too many searches, try again in a minute"), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		q := strings.TrimSpace(c.Query("q"))
		if q == "" {
			return content.ValidationError{Msg: "q is required", Field: "q"}
		}
		lang, err := d.Store.AdminLanguage(c.Context(), c.Query("lang"))
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		entries, err := d.Store.ListAll(c.Context(), content.ListFilter{AuthorID: ownEntriesOnly(u), Lang: lang, Q: q,
			Limit: limit, Offset: offset})
		if err != nil {
			return err
		}
		out := shellSearch{Lang: lang, Entries: make([]shellEntryHit, 0, len(entries)), Media: []media.Item{}, Settings: []shellSettingHit{}}
		for _, e := range entries {
			out.Entries = append(out.Entries, shellEntryHit{ID: e.ID, Type: e.Type, Lang: e.Lang, Slug: e.Slug, Title: e.Title,
				Status: e.Status, UpdatedAt: e.UpdatedAt})
		}
		if u.Has(auth.CapMediaUpload) {
			if out.Media, err = d.Media.Search(c.Context(), q, lang, limit, offset); err != nil {
				return err
			}
		}
		if u.Has(auth.CapSettingsManage) {
			out.Settings = matchSettings(q, limit, offset)
		}
		return sendData(c, fiber.StatusOK, out)
	})
	adm.Get("/maintenance", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		s, err := d.SiteSettings.Public(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, fiber.Map{"maintenance_mode": s.MaintenanceMode})
	})
}

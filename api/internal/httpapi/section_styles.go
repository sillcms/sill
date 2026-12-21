package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

// SectionStylesPath is where the renderer serves the active theme's section
// styles (web/src/pages/section-styles.json.ts). Themes are site code, so the
// renderer is the one place that knows them; the API passes them on because
// the admin talks only to the API.
const SectionStylesPath = "/section-styles.json"

const (
	sectionStylesTimeout  = 3 * time.Second
	sectionStylesMaxBytes = 64 << 10
)

// SectionStyle is one look a theme offers for a section type.
type SectionStyle struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// SectionStyles is the active theme's styles by section _type.
type SectionStyles struct {
	Theme  string                    `json:"theme"`
	Styles map[string][]SectionStyle `json:"styles"`
}

func registerSectionStyleRoutes(adm fiber.Router, d Deps) {
	client := &http.Client{Timeout: sectionStylesTimeout}
	adm.Get("/section-styles", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		styles, err := fetchSectionStyles(c.Context(), client, d.RenderOrigin)
		if err != nil {
			slog.Warn("read section styles from the renderer", "event", "section_styles.fetch_failed", "err", err)
			return fiber.NewError(fiber.StatusServiceUnavailable, "the site's section styles could not be read; try again shortly")
		}
		return sendData(c, fiber.StatusOK, styles)
	})
}

func fetchSectionStyles(ctx context.Context, client *http.Client, origin string) (SectionStyles, error) {
	if origin == "" {
		return SectionStyles{}, fmt.Errorf("no renderer origin")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(origin, "/")+SectionStylesPath, nil)
	if err != nil {
		return SectionStyles{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return SectionStyles{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return SectionStyles{}, fmt.Errorf("renderer answered %d", res.StatusCode)
	}
	var in SectionStyles
	if err := json.NewDecoder(io.LimitReader(res.Body, sectionStylesMaxBytes)).Decode(&in); err != nil {
		return SectionStyles{}, fmt.Errorf("decode section styles: %w", err)
	}
	// Only keys a section could store reach the admin, so a theme typo shows
	// up as a missing choice instead of one that fails on save.
	out := SectionStyles{Theme: in.Theme, Styles: map[string][]SectionStyle{}}
	for typ, list := range in.Styles {
		if !content.IsSection(typ) {
			continue
		}
		for _, s := range list {
			if content.SectionStylePattern.MatchString(s.Key) && strings.TrimSpace(s.Label) != "" {
				out.Styles[typ] = append(out.Styles[typ], s)
			}
		}
	}
	return out, nil
}

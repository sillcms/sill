package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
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
	// Brief enough that a theme deploy shows up in the editor almost at once.
	sectionStylesCacheTTL = 15 * time.Second
)

// SectionStyle is one look a theme offers for a section type.
type SectionStyle struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// SectionStyles is the active theme's styles by section _type. ServerTheme is
// the theme the renderer's SITE_THEME gives while none is chosen in the admin.
type SectionStyles struct {
	Theme       string                    `json:"theme"`
	ServerTheme string                    `json:"server_theme,omitempty"`
	Styles      map[string][]SectionStyle `json:"styles"`
}

// SectionStylesCache is one API process's short memory of the renderer's answer.
type SectionStylesCache struct {
	mu         sync.Mutex
	until      time.Time
	styles     SectionStyles
	flight     *sectionStylesFetch
	generation uint64
}

type sectionStylesFetch struct {
	done       chan struct{}
	generation uint64
	styles     SectionStyles
	err        error
}

// One renderer read serves every admin caller for a few seconds. A cancelled
// ctx ends only its caller's wait: the shared read runs without that
// cancellation so every waiter gets the same answer, failure included. Fiber
// does not cancel a request's context when the client disconnects, so for a
// request sectionStylesTimeout bounds the wait. Only a success is cached.
func (c *SectionStylesCache) read(ctx context.Context, client *http.Client, origin string) (SectionStyles, error) {
	c.mu.Lock()
	if now := time.Now(); now.Before(c.until) {
		styles := c.styles
		c.mu.Unlock()
		return styles, nil
	}
	flight := c.flight
	if flight == nil {
		flight = &sectionStylesFetch{done: make(chan struct{}), generation: c.generation}
		c.flight = flight
		go c.fetch(context.WithoutCancel(ctx), client, origin, flight)
	}
	c.mu.Unlock()

	select {
	case <-flight.done:
		return flight.styles, flight.err
	case <-ctx.Done():
		return SectionStyles{}, ctx.Err()
	}
}

func (c *SectionStylesCache) fetch(ctx context.Context, client *http.Client, origin string, flight *sectionStylesFetch) {
	styles, err := fetchSectionStyles(ctx, client, origin)
	flight.styles = styles
	flight.err = err

	// The flight is cleared before its waiters wake, so one that asks again
	// after a failure starts a new read.
	c.mu.Lock()
	if err == nil && flight.generation == c.generation {
		c.styles = styles
		c.until = time.Now().Add(sectionStylesCacheTTL)
	}
	if c.flight == flight {
		c.flight = nil
	}
	c.mu.Unlock()
	close(flight.done)
}

// Forget drops the kept answer and detaches a read in flight, whose answer can
// predate the settings save that caused the forget.
func (c *SectionStylesCache) Forget() {
	c.mu.Lock()
	c.until = time.Time{}
	c.styles = SectionStyles{}
	c.flight = nil
	c.generation++
	c.mu.Unlock()
}

func registerSectionStyleRoutes(adm fiber.Router, d Deps) {
	client := &http.Client{Timeout: sectionStylesTimeout}
	cache := d.SectionStyles
	adm.Get("/section-styles", auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		styles, err := cache.read(c.Context(), client, d.RenderOrigin)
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
	if strings.TrimSpace(in.Theme) == "" || in.Styles == nil {
		return SectionStyles{}, fmt.Errorf("renderer answered a malformed section styles object")
	}
	// Only keys a section could store reach the admin, so a theme typo shows
	// up as a missing choice instead of one that fails on save.
	out := SectionStyles{Theme: in.Theme, ServerTheme: in.ServerTheme, Styles: map[string][]SectionStyle{}}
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

// Package config reads the API's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"gocms/api/internal/logging"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DatabaseURL      logging.Secret
	ListenAddr       string
	SiteListenAddr   string
	RenderOriginURL  string
	PublicToken      logging.Secret
	DeployHookURL    logging.Secret
	DeployHookSecret logging.Secret
	DeployDebounce   time.Duration
	CMSSigningKey    logging.Secret
	PageCache        string
	PageCacheMaxMB   int
	PageCacheTTL     time.Duration
	Publishers       []string
	MediaDriver      string
	MediaDir         string
	MediaMaxMB       int
	LogRequests      bool

	SiteRenderMode     string
	StaticOutputDir    string
	WebDir             string
	StaticBuildCmd     string
	StaticBuildTimeout time.Duration
	CMSAPIURL          string
	SiteURL            string
	PublicAPIRate      int
	TrustedProxies     []string
}

func Load() (Config, error) {
	c := Config{
		DatabaseURL:      logging.Secret(os.Getenv("DATABASE_URL")),
		ListenAddr:       getenv("LISTEN_ADDR", ":8795"),
		SiteListenAddr:   getenv("SITE_LISTEN_ADDR", ":8080"),
		RenderOriginURL:  getenv("RENDER_ORIGIN_URL", "http://localhost:4321"),
		PublicToken:      logging.Secret(os.Getenv("PUBLIC_TOKEN")),
		DeployHookURL:    logging.Secret(os.Getenv("DEPLOY_HOOK_URL")),
		DeployHookSecret: logging.Secret(os.Getenv("DEPLOY_HOOK_SECRET")),
		DeployDebounce:   30 * time.Second,
		CMSSigningKey:    logging.Secret(os.Getenv("CMS_SIGNING_KEY")),
		PageCache:        getenv("PAGE_CACHE", "memory"),
		PageCacheMaxMB:   256,
		PageCacheTTL:     time.Minute,
		Publishers:       []string{"cache"},
		MediaDriver:      getenv("MEDIA_DRIVER", "local"),
		MediaDir:         getenv("MEDIA_DIR", "./data/media"),
		MediaMaxMB:       10,
		LogRequests:      true,

		SiteRenderMode:     getenv("SITE_RENDER_MODE", "live"),
		StaticOutputDir:    getenv("STATIC_OUTPUT_DIR", "./data/site"),
		WebDir:             getenv("WEB_DIR", "../web"),
		StaticBuildCmd:     getenv("STATIC_BUILD_CMD", "bun run build"),
		StaticBuildTimeout: 10 * time.Minute,
		CMSAPIURL:          getenv("CMS_API_URL", "http://localhost:8795"),
		SiteURL:            getenv("SITE_URL", "http://localhost:8080"),
		PublicAPIRate:      120,
	}
	if v := os.Getenv("DEPLOY_DEBOUNCE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("DEPLOY_DEBOUNCE: " + err.Error())
		}
		c.DeployDebounce = d
	}
	if v := os.Getenv("PAGE_CACHE_MAX_MB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return c, fmt.Errorf("PAGE_CACHE_MAX_MB must be a positive integer")
		}
		c.PageCacheMaxMB = n
	}
	if v := os.Getenv("PAGE_CACHE_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("PAGE_CACHE_TTL: " + err.Error())
		}
		if d < time.Second {
			return c, errors.New("PAGE_CACHE_TTL must be at least 1s")
		}
		c.PageCacheTTL = d
	}
	if v := os.Getenv("STATIC_BUILD_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("STATIC_BUILD_TIMEOUT: " + err.Error())
		}
		if d <= 0 {
			return c, errors.New("STATIC_BUILD_TIMEOUT must be positive")
		}
		c.StaticBuildTimeout = d
	}
	if v := os.Getenv("MEDIA_MAX_MB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return c, errors.New("MEDIA_MAX_MB must be a positive integer")
		}
		c.MediaMaxMB = n
	}
	if v := os.Getenv("LOG_REQUESTS"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return c, errors.New("LOG_REQUESTS must be a boolean")
		}
		c.LogRequests = enabled
	}
	if v := os.Getenv("PUBLIC_API_RATE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return c, errors.New("PUBLIC_API_RATE must be a non-negative integer")
		}
		c.PublicAPIRate = n
	}
	if v := os.Getenv("TRUSTED_PROXIES"); v != "" {
		for _, proxy := range strings.Split(v, ",") {
			proxy = strings.TrimSpace(proxy)
			if proxy == "" {
				continue
			}
			if _, _, err := net.ParseCIDR(proxy); err != nil {
				return c, fmt.Errorf("TRUSTED_PROXIES entry %q must be a CIDR", proxy)
			}
			c.TrustedProxies = append(c.TrustedProxies, proxy)
		}
	}
	if v := os.Getenv("PUBLISHERS"); v != "" {
		c.Publishers = nil
		for _, name := range strings.Split(v, ",") {
			name = strings.ToLower(strings.TrimSpace(name))
			if name != "" {
				c.Publishers = append(c.Publishers, name)
			}
		}
		if len(c.Publishers) == 0 {
			return c, errors.New("PUBLISHERS must name at least one publisher")
		}
	}
	switch c.PageCache {
	case "memory", "off":
	default:
		return c, errors.New("PAGE_CACHE must be memory or off")
	}
	if c.MediaDriver != "local" {
		return c, fmt.Errorf("unknown MEDIA_DRIVER %q (supported: local)", c.MediaDriver)
	}
	for _, name := range c.Publishers {
		switch name {
		case "cache":
		case "static":
		case "webhook":
			if c.DeployHookURL == "" {
				return c, errors.New("DEPLOY_HOOK_URL is required when PUBLISHERS includes webhook")
			}
		default:
			return c, fmt.Errorf("unknown publisher %q", name)
		}
	}
	switch c.SiteRenderMode {
	case "live":
	case "static":
		found := false
		for _, name := range c.Publishers {
			if name == "static" {
				found = true
			}
		}
		if !found {
			return c, errors.New("PUBLISHERS must include static when SITE_RENDER_MODE=static")
		}
	default:
		return c, errors.New("SITE_RENDER_MODE must be live or static")
	}
	siteURL, err := url.Parse(c.SiteURL)
	if err != nil || siteURL.Host == "" || (siteURL.Scheme != "http" && siteURL.Scheme != "https") {
		return c, errors.New("SITE_URL must be an absolute http(s) URL")
	}
	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL is required")
	}
	if len(c.PublicToken) < 16 {
		return c, errors.New("PUBLIC_TOKEN must be at least 16 characters")
	}
	return c, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// Package config reads the API's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DatabaseURL      string
	ListenAddr       string
	SiteListenAddr   string
	RenderOriginURL  string
	PublicToken      string
	DeployHookURL    string
	DeployHookSecret string
	DeployDebounce   time.Duration
	PageCache        string
	PageCacheMaxMB   int
	PageCacheTTL     time.Duration
	Publishers       []string
	MediaDriver      string
	MediaDir         string
	MediaMaxMB       int
}

func Load() (Config, error) {
	c := Config{
		DatabaseURL:      os.Getenv("DATABASE_URL"),
		ListenAddr:       getenv("LISTEN_ADDR", ":8795"),
		SiteListenAddr:   getenv("SITE_LISTEN_ADDR", ":8080"),
		RenderOriginURL:  getenv("RENDER_ORIGIN_URL", "http://localhost:4321"),
		PublicToken:      os.Getenv("PUBLIC_TOKEN"),
		DeployHookURL:    os.Getenv("DEPLOY_HOOK_URL"),
		DeployHookSecret: os.Getenv("DEPLOY_HOOK_SECRET"),
		DeployDebounce:   30 * time.Second,
		PageCache:        getenv("PAGE_CACHE", "memory"),
		PageCacheMaxMB:   256,
		PageCacheTTL:     time.Minute,
		Publishers:       []string{"cache"},
		MediaDriver:      getenv("MEDIA_DRIVER", "local"),
		MediaDir:         getenv("MEDIA_DIR", "./data/media"),
		MediaMaxMB:       10,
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
	if v := os.Getenv("MEDIA_MAX_MB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return c, errors.New("MEDIA_MAX_MB must be a positive integer")
		}
		c.MediaMaxMB = n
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
		case "webhook":
			if c.DeployHookURL == "" {
				return c, errors.New("DEPLOY_HOOK_URL is required when PUBLISHERS includes webhook")
			}
		default:
			return c, fmt.Errorf("unknown publisher %q", name)
		}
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

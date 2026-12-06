// Package config reads the API's settings from the environment.
package config

import (
	"errors"
	"os"
	"time"
)

type Config struct {
	DatabaseURL      string
	ListenAddr       string
	AdminToken       string
	PublicToken      string
	DeployHookURL    string
	DeployHookSecret string
	DeployDebounce   time.Duration
}

func Load() (Config, error) {
	c := Config{
		DatabaseURL:      os.Getenv("DATABASE_URL"),
		ListenAddr:       getenv("LISTEN_ADDR", ":8795"),
		AdminToken:       os.Getenv("ADMIN_TOKEN"),
		PublicToken:      os.Getenv("PUBLIC_TOKEN"),
		DeployHookURL:    os.Getenv("DEPLOY_HOOK_URL"),
		DeployHookSecret: os.Getenv("DEPLOY_HOOK_SECRET"),
		DeployDebounce:   30 * time.Second,
	}
	if v := os.Getenv("DEPLOY_DEBOUNCE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("DEPLOY_DEBOUNCE: " + err.Error())
		}
		c.DeployDebounce = d
	}
	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL is required")
	}
	if len(c.AdminToken) < 16 || len(c.PublicToken) < 16 {
		return c, errors.New("ADMIN_TOKEN and PUBLIC_TOKEN must each be at least 16 characters")
	}
	if c.AdminToken == c.PublicToken {
		return c, errors.New("ADMIN_TOKEN and PUBLIC_TOKEN must differ")
	}
	return c, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"

	"gocms/api/internal/config"
)

func sessionEncryptionSecret(cfg config.Config) (string, error) {
	if cfg.SessionEncryptionKey != "" {
		return string(cfg.SessionEncryptionKey), nil
	}
	if cfg.Environment == "production" {
		return "", errors.New("SESSION_ENCRYPTION_KEY is required when APP_ENV=production")
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(key[:]), nil
}

func twoFactorEncryptionSecret(cfg config.Config) (string, error) {
	if cfg.TOTPEncryptionKey != "" {
		return string(cfg.TOTPEncryptionKey), nil
	}
	if cfg.Environment == "production" {
		return "", errors.New("TOTP_ENCRYPTION_KEY is required when APP_ENV=production")
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(key[:]), nil
}

package main

import (
	"strings"
	"testing"

	"gocms/api/internal/config"
)

func TestSessionEncryptionSecretRequiresDedicatedKeyInProduction(t *testing.T) {
	_, err := sessionEncryptionSecret(config.Config{
		Environment:          "production",
		SessionEncryptionKey: "",
	})
	if err == nil || !strings.Contains(err.Error(), "SESSION_ENCRYPTION_KEY") {
		t.Fatalf("err = %v, want a SESSION_ENCRYPTION_KEY requirement", err)
	}
}

func TestSessionEncryptionSecretGeneratesRandomDevelopmentKeys(t *testing.T) {
	cfg := config.Config{
		Environment: "development",
	}
	first, err := sessionEncryptionSecret(cfg)
	if err != nil {
		t.Fatalf("first development key: %v", err)
	}
	second, err := sessionEncryptionSecret(cfg)
	if err != nil {
		t.Fatalf("second development key: %v", err)
	}
	if len(first) != 64 || first == second {
		t.Fatalf("generated keys len/equality = %d/%v, want 32 random bytes hex-encoded, different per call", len(first), first == second)
	}
}

func TestSessionEncryptionSecretUsesConfiguredKey(t *testing.T) {
	got, err := sessionEncryptionSecret(config.Config{
		Environment:          "production",
		SessionEncryptionKey: "1234567890123456",
	})
	if err != nil || got != "1234567890123456" {
		t.Fatalf("configured key = %q, %v", got, err)
	}
}

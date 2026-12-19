package config

import "testing"

func TestLoadReadsAIPolicyDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, name := range []string{"SITE_AI_SEARCH", "SITE_AI_INPUT", "SITE_AI_TRAIN"} {
		t.Setenv(name, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.SiteAISearch || !cfg.SiteAIInput || cfg.SiteAITrain {
		t.Fatalf("AI policy defaults = %v %v %v, want true true false (web/aipolicy-env.mjs)", cfg.SiteAISearch, cfg.SiteAIInput, cfg.SiteAITrain)
	}

	t.Setenv("SITE_AI_SEARCH", "no")
	t.Setenv("SITE_AI_TRAIN", "yes")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteAISearch || !cfg.SiteAIInput || !cfg.SiteAITrain {
		t.Fatalf("AI policy from env = %v %v %v, want false true true", cfg.SiteAISearch, cfg.SiteAIInput, cfg.SiteAITrain)
	}
}

func TestLoadRefusesAIPolicyValueOtherThanYesOrNo(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("SITE_AI_TRAIN", "true")
	if _, err := Load(); err == nil || err.Error() != "SITE_AI_TRAIN must be yes or no" {
		t.Fatalf("Load with SITE_AI_TRAIN=true: err = %v, want a yes-or-no error", err)
	}
}

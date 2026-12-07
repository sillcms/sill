package httpapi

import (
	"testing"
	"time"
)

func TestAPIListenerHasTimeouts(t *testing.T) {
	cfg := New(Deps{MediaMaxBytes: 1 << 20}).Config()
	if cfg.ReadTimeout <= 0 || cfg.WriteTimeout <= 0 || cfg.IdleTimeout <= 0 {
		t.Fatalf("read/write/idle timeouts = %s/%s/%s; a trickling client holds the connection forever", cfg.ReadTimeout, cfg.WriteTimeout, cfg.IdleTimeout)
	}
}

func TestAPIReadTimeoutFitsASlowFullSizeUpload(t *testing.T) {
	const limit = 10 << 20
	cfg := New(Deps{MediaMaxBytes: limit}).Config()
	// A 10 MiB upload at 256 kbit/s takes about 5.5 minutes.
	if need := time.Duration(limit/(32<<10)) * time.Second; cfg.ReadTimeout < need {
		t.Fatalf("ReadTimeout = %s; a %d-byte upload at 32 KiB/s needs %s", cfg.ReadTimeout, limit, need)
	}
}

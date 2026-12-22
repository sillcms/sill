package httpapi

import "testing"

func TestAPIListenerHasTimeouts(t *testing.T) {
	cfg := New(Deps{MediaMaxBytes: 1 << 20}).Config()
	if cfg.ReadTimeout <= 0 || cfg.WriteTimeout <= 0 || cfg.IdleTimeout <= 0 {
		t.Fatalf("read/write/idle timeouts = %s/%s/%s; a trickling client holds the connection forever", cfg.ReadTimeout, cfg.WriteTimeout, cfg.IdleTimeout)
	}
}

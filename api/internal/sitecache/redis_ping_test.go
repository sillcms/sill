package sitecache

import (
	"os"
	"testing"
)

func TestRedisPingFailsWhenUnreachable(t *testing.T) {
	s, err := NewRedisStore("redis://127.0.0.1:1/0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Ping(t.Context()); err == nil {
		t.Fatal("Ping on a closed port = nil, want an error")
	}
}

func TestRedisPingReachesServer(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	s, err := NewRedisStore(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Ping(t.Context()); err != nil {
		t.Fatalf("Ping = %v, want nil", err)
	}
}

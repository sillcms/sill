package importer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMediaFetcherFetchesPublicRedirect(t *testing.T) {
	network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/image", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("asset bytes"))
	})
	data, failure, err := network.fetcher.fetch(t.Context(), "http://media.example/start", 1024)
	if err != nil {
		t.Fatalf("fetch error = %v", err)
	}
	if failure != "" || string(data) != "asset bytes" {
		t.Fatalf("fetch = %q failure %q, want asset bytes without failure", data, failure)
	}
	if hits := network.hits.Load(); hits != 2 {
		t.Fatalf("requests = %d, want the redirect and final asset", hits)
	}
}

func TestMediaFetcherFetchesHTTPS(t *testing.T) {
	hits := &atomic.Int32{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("tls asset"))
	}))
	t.Cleanup(server.Close)
	lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
		if host != "media.example.com" {
			return nil, errNonPublicMediaAddress
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	dialer := &net.Dialer{}
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, server.Listener.Addr().String())
	}
	fetcher := newMediaFetcherWithNet(lookup, dial)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	fetcher.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}

	data, failure, err := fetcher.fetch(t.Context(), "https://media.example.com/image", 1024)
	if err != nil {
		t.Fatalf("fetch error = %v", err)
	}
	if failure != "" || string(data) != "tls asset" || hits.Load() != 1 {
		t.Fatalf("fetch = %q failure %q hits %d, want the TLS asset", data, failure, hits.Load())
	}
}

func TestMediaFetcherRefusesNonPublicAddresses(t *testing.T) {
	for _, rawURL := range []string{
		"http://127.0.0.1/asset.png",
		"http://[::1]/asset.png",
		"http://169.254.1.1/asset.png",
		"http://224.0.0.1/asset.png",
		"http://private.example/asset.png",
		"http://mixed.example/asset.png",
	} {
		t.Run(rawURL, func(t *testing.T) {
			network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
				t.Error("non-public URL reached the test server")
			})
			_, failure, err := network.fetcher.fetch(t.Context(), rawURL, 1024)
			if err != nil {
				t.Fatalf("fetch error = %v", err)
			}
			if failure != "the file host is not public" {
				t.Fatalf("failure = %q, want a non-public host refusal", failure)
			}
			if hits := network.hits.Load(); hits != 0 {
				t.Fatalf("requests = %d, want 0", hits)
			}
		})
	}
}

func TestMediaFetcherRefusesRedirectToPrivateAddress(t *testing.T) {
	network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1/private.png", http.StatusFound)
	})
	_, failure, err := network.fetcher.fetch(t.Context(), "http://media.example/start", 1024)
	if err != nil {
		t.Fatalf("fetch error = %v", err)
	}
	if failure != "the file host is not public" {
		t.Fatalf("failure = %q, want a non-public redirect refusal", failure)
	}
	if hits := network.hits.Load(); hits != 1 {
		t.Fatalf("requests = %d, want only the initial public request", hits)
	}
}

func TestMediaFetcherRecordsSizeAndAvailabilityFailures(t *testing.T) {
	t.Run("oversized body", func(t *testing.T) {
		network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(make([]byte, 11))
		})
		_, failure, err := network.fetcher.fetch(t.Context(), "http://media.example/large.png", 10)
		if err != nil {
			t.Fatalf("fetch error = %v", err)
		}
		if failure != "file is too large" {
			t.Fatalf("failure = %q, want file is too large", failure)
		}
	})
	t.Run("unavailable asset", func(t *testing.T) {
		network := newMediaTestNetwork(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "missing", http.StatusBadGateway)
		})
		_, failure, err := network.fetcher.fetch(t.Context(), "http://media.example/missing.png", 10)
		if err != nil {
			t.Fatalf("fetch error = %v", err)
		}
		if failure != "could not fetch the file" || strings.Contains(failure, "missing") {
			t.Fatalf("failure = %q, want a safe unavailable-file failure", failure)
		}
	})
}

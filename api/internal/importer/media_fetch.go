package importer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"gocms/api/internal/botauth"
)

const mediaFetchTimeout = 30 * time.Second

var errNonPublicMediaAddress = errors.New("media host is not public")

type lookupPublicIPs func(ctx context.Context, host string) ([]netip.Addr, error)
type dialAddress func(ctx context.Context, network, address string) (net.Conn, error)

type mediaFetcher struct {
	client *http.Client
	lookup lookupPublicIPs
}

func newMediaFetcher() *mediaFetcher {
	dialer := &net.Dialer{Timeout: mediaFetchTimeout}
	return newMediaFetcherWithNet(defaultPublicLookup, dialer.DialContext)
}

func defaultPublicLookup(ctx context.Context, host string) ([]netip.Addr, error) {
	found, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]netip.Addr, 0, len(found))
	for _, ip := range found {
		addr, ok := netip.AddrFromSlice(ip.IP)
		if !ok {
			continue
		}
		ips = append(ips, addr.Unmap())
	}
	return ips, nil
}

func newMediaFetcherWithNet(lookup lookupPublicIPs, dial dialAddress) *mediaFetcher {
	f := &mediaFetcher{lookup: lookup}
	f.client = &http.Client{
		Timeout: mediaFetchTimeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return f.dialPublic(ctx, network, address, dial)
			},
			ForceAttemptHTTP2:      true,
			TLSHandshakeTimeout:    10 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return f.checkURL(req.Context(), req.URL)
		},
	}
	return f
}

func (f *mediaFetcher) checkURL(ctx context.Context, u *url.URL) error {
	if u == nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("unsupported media URL")
	}
	_, err := f.publicIPs(ctx, u.Hostname())
	return err
}

func (f *mediaFetcher) publicIPs(ctx context.Context, host string) ([]netip.Addr, error) {
	host = strings.TrimSuffix(host, ".")
	if host == "" || strings.ContainsFunc(host, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return nil, errors.New("unsupported media host")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !botauth.IsPublicAddr(ip) {
			return nil, errNonPublicMediaAddress
		}
		return []netip.Addr{ip.Unmap()}, nil
	}
	ips, err := f.lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve media host: %w", err)
	}
	if len(ips) == 0 {
		return nil, errors.New("media host has no addresses")
	}
	for _, ip := range ips {
		if !botauth.IsPublicAddr(ip) {
			return nil, errNonPublicMediaAddress
		}
	}
	return ips, nil
}

func (f *mediaFetcher) dialPublic(ctx context.Context, network, address string, dial dialAddress) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := f.publicIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	var last error
	for _, ip := range ips {
		conn, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("media host has no addresses")
	}
	return nil, last
}

// fetch downloads one attachment within the media size cap. The string result
// is the safe per-item failure recorded for expected fetch failures; error is
// reserved for cancellation of the job itself.
func (f *mediaFetcher) fetch(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, mediaFetchTimeout)
	defer cancel()
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, "the file URL is not usable", nil
	}
	if err := f.checkURL(fetchCtx, u); err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, fetchFailureReason(err), nil
	}
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "the file URL is not usable", nil
	}
	resp, err := f.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, fetchFailureReason(err), nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, "could not fetch the file", nil
	}
	if resp.ContentLength > maxBytes {
		return nil, "file is too large", nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "could not fetch the file", nil
	}
	if int64(len(data)) > maxBytes {
		return nil, "file is too large", nil
	}
	return data, "", nil
}

func fetchFailureReason(err error) string {
	if errors.Is(err, errNonPublicMediaAddress) {
		return "the file host is not public"
	}
	return "could not fetch the file"
}

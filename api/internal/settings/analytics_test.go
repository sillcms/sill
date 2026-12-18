package settings

import (
	"errors"
	"strings"
	"testing"

	"gocms/api/internal/testdb"
)

func TestAnalyticsInputNormalize(t *testing.T) {
	plausible := AnalyticsProviderPlausible
	for _, siteID := range []string{"example.com", "sub.example.com", "xn--nxasmq6b.example.com", "example.co.uk"} {
		in := AnalyticsInput{Provider: &plausible, SiteID: siteID}
		if err := in.normalize(); err != nil {
			t.Errorf("normalize(%q) = %v, want ok", siteID, err)
		}
	}
	for _, siteID := range []string{"https://example.com", "not a domain", "Example.com", "example.com/path", "example..com", "-example.com", "example-.com", "example.c_m"} {
		in := AnalyticsInput{Provider: &plausible, SiteID: siteID}
		err := in.normalize()
		var v ValidationError
		if !errors.As(err, &v) || v.Field != "site_id" {
			t.Errorf("normalize(%q) = %v, want ValidationError naming site_id", siteID, err)
		}
	}
	other := "matomo"
	in := AnalyticsInput{Provider: &other, SiteID: "example.com"}
	err := in.normalize()
	var v ValidationError
	if !errors.As(err, &v) || v.Field != "provider" {
		t.Fatalf("normalize(matomo) = %v, want ValidationError naming provider", err)
	}

	in = AnalyticsInput{Provider: nil, SiteID: "example.com", ShowHomeCard: true}
	if err := in.normalize(); err != nil || in.SiteID != "" || in.ShowHomeCard {
		t.Fatalf("disconnect normalize = %+v, %v; want empty site id and no home card", in, err)
	}
}

func TestPutAnalyticsStoresStatusAndPurgesSite(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()
	plausible := AnalyticsProviderPlausible

	got, err := store.PutAnalytics(ctx, AnalyticsInput{Provider: &plausible, SiteID: "example.com", ShowHomeCard: true})
	if err != nil {
		t.Fatalf("put analytics: %v", err)
	}
	if got.Provider == nil || *got.Provider != plausible || got.SiteID == nil || *got.SiteID != "example.com" || !got.ShowHomeCard {
		t.Fatalf("put analytics returned %+v", got)
	}
	if len(notify.Calls()) != 1 || len(notify.Calls()[0]) != 1 || notify.Calls()[0][0] != "site" {
		t.Fatalf("notified tags = %v, want one site purge", notify.Calls())
	}
	var status, summary string
	if err := pool.QueryRow(ctx, `SELECT status, summary FROM integrations WHERE provider = 'analytics'`).Scan(&status, &summary); err != nil {
		t.Fatalf("read integration status: %v", err)
	}
	if status != "connected" || !strings.Contains(summary, "example.com") {
		t.Fatalf("integration row = %q %q, want connected with the site id", status, summary)
	}

	pub, err := store.Public(ctx)
	if err != nil {
		t.Fatalf("public settings: %v", err)
	}
	if pub.Analytics == nil || pub.Analytics.Provider != plausible || pub.Analytics.SiteID != "example.com" {
		t.Fatalf("public analytics = %+v", pub.Analytics)
	}

	before := len(notify.Calls())
	_, err = store.PutAnalytics(ctx, AnalyticsInput{Provider: &plausible, SiteID: "https://example.com"})
	var v ValidationError
	if !errors.As(err, &v) || v.Field != "site_id" {
		t.Fatalf("invalid put = %v, want ValidationError naming site_id", err)
	}
	if len(notify.Calls()) != before {
		t.Fatalf("invalid put queued a publish: %v", notify.Calls())
	}
	got, err = store.GetAnalytics(ctx)
	if err != nil {
		t.Fatalf("get analytics: %v", err)
	}
	if got.SiteID == nil || *got.SiteID != "example.com" || !got.ShowHomeCard {
		t.Fatalf("invalid put changed the connection to %+v", got)
	}

	got, err = store.PutAnalytics(ctx, AnalyticsInput{Provider: nil})
	if err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if got.Provider != nil || got.SiteID != nil || got.ShowHomeCard {
		t.Fatalf("disconnect returned %+v", got)
	}
	pub, err = store.Public(ctx)
	if err != nil {
		t.Fatalf("public after disconnect: %v", err)
	}
	if pub.Analytics != nil {
		t.Fatalf("public analytics after disconnect = %+v, want nil", pub.Analytics)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM integrations WHERE provider = 'analytics'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("analytics integration rows after disconnect = %d, want none", count)
	}
}

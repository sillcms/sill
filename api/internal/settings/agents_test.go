package settings

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

func TestKnownCrawlersMatchRenderer(t *testing.T) {
	src, err := os.ReadFile("../../../web/src/lib/aipolicy.ts")
	if err != nil {
		t.Fatalf("read renderer crawler list: %v", err)
	}
	start := strings.Index(string(src), "AI_CRAWLERS")
	if start < 0 {
		t.Fatal("AI_CRAWLERS not found in web/src/lib/aipolicy.ts")
	}
	var web []string
	for _, m := range regexp.MustCompile(`userAgent: "([^"]+)"`).FindAllStringSubmatch(string(src[start:]), -1) {
		web = append(web, m[1])
	}
	if !slices.Equal(web, KnownCrawlers) {
		t.Fatalf("KnownCrawlers = %v, AI_CRAWLERS = %v; keep them in step", KnownCrawlers, web)
	}
}

func TestAgentSettingsRejectsUnknownCrawlerAndRule(t *testing.T) {
	for _, body := range []string{
		`{"agent_settings": {"ai_crawlers": {"NotABot": "block"}}}`,
		`{"agent_settings": {"ai_crawlers": {"GPTBot": "maybe"}}}`,
	} {
		in, err := DecodeInput(strings.NewReader(body))
		if err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
		err = in.normalize()
		var v ValidationError
		if !errors.As(err, &v) || v.Field != "agent_settings.ai_crawlers" {
			t.Errorf("normalize(%s) = %v, want a validation error on agent_settings.ai_crawlers", body, err)
		}
	}
	if _, err := DecodeInput(strings.NewReader(`{"agent_settings": {"surfaces": {"rss": true}}}`)); err == nil {
		t.Error("unknown surface accepted")
	}
}

func TestAgentSettingsRoundTrip(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()

	got, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.AgentSettings.AIPolicy != (AIPolicy{}) || len(got.AgentSettings.AICrawlers) != 0 ||
		got.AgentSettings.Surfaces != (AgentSurfaces{}) || got.AgentSettings.JSONLD != (JSONLDSwitches{}) {
		t.Fatalf("fresh agent settings = %+v, want every field unset", got.AgentSettings)
	}

	in, err := DecodeInput(strings.NewReader(`{"agent_settings": {"ai_policy": {"ai_train": true},
		"ai_crawlers": {"GPTBot": "block"}, "surfaces": {"llms_full_txt": false}, "json_ld": {"breadcrumbs": false}}}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	got, err = store.Put(ctx, uuid.Nil, in)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	a := got.AgentSettings
	if a.AIPolicy.AITrain == nil || !*a.AIPolicy.AITrain || a.AIPolicy.Search != nil || a.AIPolicy.AIInput != nil {
		t.Fatalf("ai_policy = %+v, want ai_train true and the others unset", a.AIPolicy)
	}
	if a.AICrawlers["GPTBot"] != CrawlerBlock || a.Surfaces.LLMsFullTxt == nil || *a.Surfaces.LLMsFullTxt ||
		a.Surfaces.LLMsTxt != nil || a.JSONLD.Breadcrumbs == nil || *a.JSONLD.Breadcrumbs {
		t.Fatalf("agent settings = %+v, want the saved crawler, surface and JSON-LD values", a)
	}
	var summary string
	if err := pool.QueryRow(ctx, `SELECT summary FROM pending_publish_changes ORDER BY id DESC LIMIT 1`).Scan(&summary); err != nil || summary != "Updated site settings" {
		t.Fatalf("queued deploy change = %q, %v; want Updated site settings", summary, err)
	}

	pub, err := store.Public(ctx)
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if pub.AgentSettings.AIPolicy.AITrain == nil || !*pub.AgentSettings.AIPolicy.AITrain || pub.AgentSettings.AICrawlers["GPTBot"] != CrawlerBlock {
		t.Fatalf("public agent settings = %+v, want the stored values", pub.AgentSettings)
	}

	if _, err := store.Put(ctx, uuid.Nil, Input{}); err != nil {
		t.Fatalf("put without agent settings: %v", err)
	}
	if got, err = store.Get(ctx); err != nil || got.AgentSettings.AIPolicy.AITrain == nil {
		t.Fatalf("after a save without agent_settings = %+v, %v; want the stored values kept", got.AgentSettings, err)
	}
}

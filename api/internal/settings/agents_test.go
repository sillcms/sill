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
	if pub.AgentSettings == nil || pub.AgentSettings.AIPolicy.AITrain == nil || !*pub.AgentSettings.AIPolicy.AITrain || pub.AgentSettings.AICrawlers["GPTBot"] != CrawlerBlock {
		t.Fatalf("public agent settings = %+v, want the stored values", pub.AgentSettings)
	}

	if _, err := store.Put(ctx, uuid.Nil, Input{}); err != nil {
		t.Fatalf("put without agent settings: %v", err)
	}
	if got, err = store.Get(ctx); err != nil || got.AgentSettings.AIPolicy.AITrain == nil {
		t.Fatalf("after a save without agent_settings = %+v, %v; want the stored values kept", got.AgentSettings, err)
	}
}

func TestAgentSettingsRejectsExplicitNull(t *testing.T) {
	for body, field := range map[string]string{
		`{"agent_settings": null}`:                                "agent_settings",
		`{"agent_settings": {"ai_policy": null}}`:                 "agent_settings.ai_policy",
		`{"agent_settings": {"ai_crawlers": null}}`:               "agent_settings.ai_crawlers",
		`{"agent_settings": {"surfaces": null}}`:                  "agent_settings.surfaces",
		`{"agent_settings": {"json_ld": null}}`:                   "agent_settings.json_ld",
		`{"agent_settings": {"ai_policy": {"ai_train": null}}}`:   "agent_settings.ai_policy.ai_train",
		`{"agent_settings": {"surfaces": {"llms_txt": null}}}`:    "agent_settings.surfaces.llms_txt",
		`{"agent_settings": {"json_ld": {"organization": null}}}`: "agent_settings.json_ld.organization",
		`{"AGENT_SETTINGS": null}`:                                "agent_settings",
		`{"Agent_Settings": {"AI_Policy": null}}`:                 "agent_settings.ai_policy",
		`{"agent_settings": {"AI_CRAWLERS": null}}`:               "agent_settings.ai_crawlers",
		`{"agent_settings": {"Surfaces": {"LLMS_TXT": null}}}`:    "agent_settings.surfaces.llms_txt",
	} {
		_, err := DecodeInput(strings.NewReader(body))
		var v ValidationError
		if !errors.As(err, &v) || v.Field != field {
			t.Errorf("DecodeInput(%s) = %v, want a validation error on %s", body, err, field)
		}
	}
}

func TestAgentSettingsOmittedIsKeptAndNullRejectionPreservesStore(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	in, err := DecodeInput(strings.NewReader(`{"agent_settings": {"ai_policy": {"ai_train": true}, "ai_crawlers": {"GPTBot": "block"}}}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, err := store.Put(ctx, uuid.Nil, in); err != nil {
		t.Fatalf("put: %v", err)
	}

	if _, err := DecodeInput(strings.NewReader(`{"agent_settings": {"ai_policy": null}}`)); err == nil {
		t.Fatal("null ai_policy accepted")
	}
	got, err := store.Get(ctx)
	if err != nil || got.AgentSettings.AIPolicy.AITrain == nil || got.AgentSettings.AICrawlers["GPTBot"] != CrawlerBlock {
		t.Fatalf("after a rejected null = %+v, %v; want the stored values kept", got.AgentSettings, err)
	}

	in, err = DecodeInput(strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("decode omitted: %v", err)
	}
	if _, err := store.Put(ctx, uuid.Nil, in); err != nil {
		t.Fatalf("put omitted: %v", err)
	}
	if got, err = store.Get(ctx); err != nil || got.AgentSettings.AIPolicy.AITrain == nil {
		t.Fatalf("after omitting agent_settings = %+v, %v; want the stored values kept", got.AgentSettings, err)
	}
}

func TestDecodeAgentSettings(t *testing.T) {
	for _, stored := range []string{`null`, `{"ai_policy":"yes"}`, `[]`, `"x"`} {
		if a, err := decodeAgentSettings([]byte(stored)); err == nil {
			t.Errorf("decodeAgentSettings(%s) = %+v, want an error", stored, a)
		}
	}
	a, err := decodeAgentSettings([]byte(`{"ai_policy":{"ai_train":false}}`))
	if err != nil || a.AIPolicy.AITrain == nil || *a.AIPolicy.AITrain || a.AICrawlers == nil {
		t.Errorf("a valid value = %+v, %v", a, err)
	}
}

package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// AgentSettings holds what the site tells AI agents and crawlers. A nil
// switch means "not set": the policy then follows its SITE_AI_* variable and
// a surface or JSON-LD switch its built-in default.
type AgentSettings struct {
	AIPolicy   AIPolicy          `json:"ai_policy"`
	AICrawlers map[string]string `json:"ai_crawlers"`
	Surfaces   AgentSurfaces     `json:"surfaces"`
	JSONLD     JSONLDSwitches    `json:"json_ld"`
}

// AIPolicy is the stored AI usage policy. Each value, when set, wins over
// SITE_AI_SEARCH, SITE_AI_INPUT and SITE_AI_TRAIN.
type AIPolicy struct {
	Search  *bool `json:"search,omitempty"`
	AIInput *bool `json:"ai_input,omitempty"`
	AITrain *bool `json:"ai_train,omitempty"`
}

// AIPolicyDefault is the AI usage policy from the server environment, which
// a switch follows while AIPolicy leaves it unset.
type AIPolicyDefault struct {
	Search  bool `json:"search"`
	AIInput bool `json:"ai_input"`
	AITrain bool `json:"ai_train"`
}

// AgentSurfaces switches the files published for agents. SearchForAgents
// defaults to off, the rest to on.
type AgentSurfaces struct {
	MarkdownCopies  *bool `json:"markdown_copies,omitempty"`
	LLMsTxt         *bool `json:"llms_txt,omitempty"`
	LLMsFullTxt     *bool `json:"llms_full_txt,omitempty"`
	AgentsMD        *bool `json:"agents_md,omitempty"`
	SitemapMD       *bool `json:"sitemap_md,omitempty"`
	SearchForAgents *bool `json:"search_for_agents,omitempty"`
}

// JSONLDSwitches turns each kind of structured data on or off; all default to on.
type JSONLDSwitches struct {
	Organization *bool `json:"organization,omitempty"`
	Website      *bool `json:"website,omitempty"`
	Article      *bool `json:"article,omitempty"`
	Breadcrumbs  *bool `json:"breadcrumbs,omitempty"`
}

const (
	CrawlerAllow = "allow"
	CrawlerBlock = "block"
)

// KnownCrawlers lists the user agents an ai_crawlers rule may name. It must
// match AI_CRAWLERS in web/src/lib/aipolicy.ts; TestKnownCrawlersMatchRenderer
// fails when they differ.
var KnownCrawlers = []string{
	"GPTBot", "ClaudeBot", "Google-Extended", "CCBot", "Applebot-Extended", "Bytespider", "Meta-ExternalAgent",
	"OAI-SearchBot", "Claude-SearchBot", "PerplexityBot",
	"ChatGPT-User", "Claude-User", "Perplexity-User",
}

// decodeAgentSettings reads a stored agent_settings value. It fails on one
// AgentSettings cannot hold, a JSON null included.
func decodeAgentSettings(raw []byte) (AgentSettings, error) {
	var a *AgentSettings
	if err := json.Unmarshal(raw, &a); err != nil {
		return AgentSettings{}, err
	}
	if a == nil {
		return AgentSettings{}, errors.New("agent_settings is null")
	}
	if a.AICrawlers == nil {
		a.AICrawlers = map[string]string{}
	}
	return *a, nil
}

func (a *AgentSettings) normalize() error {
	if a.AICrawlers == nil {
		a.AICrawlers = map[string]string{}
	}
	for name, rule := range a.AICrawlers {
		if !slices.Contains(KnownCrawlers, name) {
			return ValidationError{
				Msg:   fmt.Sprintf("agent_settings.ai_crawlers: unknown crawler %q (known: %s)", name, strings.Join(KnownCrawlers, ", ")),
				Field: "agent_settings.ai_crawlers",
			}
		}
		if rule != CrawlerAllow && rule != CrawlerBlock {
			return ValidationError{
				Msg:   fmt.Sprintf("agent_settings.ai_crawlers: %s must be allow or block", name),
				Field: "agent_settings.ai_crawlers",
			}
		}
	}
	return nil
}

// rejectAgentNulls fails on an explicit null for agent_settings or any of its
// members. Decoding turns null into an empty value, which a PUT would store
// over the whole configuration. Keys are matched with strings.EqualFold, the
// rule encoding/json uses for struct fields, so a differently cased key
// cannot slip past the check and still reach the struct.
func rejectAgentNulls(body []byte) error {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return nil
	}
	for name, raw := range top {
		if strings.EqualFold(name, "agent_settings") {
			if err := rejectNulls("agent_settings", raw, 3); err != nil {
				return err
			}
		}
	}
	return nil
}

// rejectNulls checks raw, a value at path, and descends depth object levels.
func rejectNulls(path string, raw json.RawMessage, depth int) error {
	if raw == nil {
		return nil
	}
	if string(bytes.TrimSpace(raw)) == "null" {
		if path == "agent_settings" {
			return ValidationError{Msg: "agent_settings must not be null; omit agent_settings entirely to keep the stored settings, or send the complete object to replace them", Field: path}
		}
		return ValidationError{Msg: path + " must not be null; a supplied agent_settings replaces all stored agent settings, so send every member with a value", Field: path}
	}
	if depth == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	for name, v := range obj {
		// Report the canonical lower-case field name whatever the key's case.
		canon := strings.ToLower(name)
		if canon == "ai_crawlers" {
			// Rule names are user data; only the map itself must not be null.
			if err := rejectNulls(path+"."+canon, v, 0); err != nil {
				return err
			}
			continue
		}
		if err := rejectNulls(path+"."+canon, v, depth-1); err != nil {
			return err
		}
	}
	return nil
}

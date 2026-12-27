package mcpserver

import (
	"context"
	"embed"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gocms/api/internal/auth"
)

// promptFiles holds the text of each prompt as prompts/<name>.md. "{{saving}}"
// in a text stands for prompts/saving.md, and "{{<argument>}}" for the value of
// the prompt's argument. Tools, arguments and fields are written in backticks,
// which is how a prompt's text says which tools it needs.
//
//go:embed prompts/*.md
var promptFiles embed.FS

// promptSpec is a ready-made task a person picks in their assistant. Every
// prompt takes one argument, and it is required.
type promptSpec struct {
	name, title, description string
	argument                 promptArgument
}

// promptArgument is a prompt's argument. parse returns the value to put in the
// text and refuses anything that isn't of the argument's strict format, so a
// value never reads as part of the prompt's instructions.
type promptArgument struct {
	name, title, description string
	parse                    func(string) (string, error)
}

var entryIDArgument = promptArgument{
	name: "entry_id", title: "Entry id",
	description: "The id of the entry, a UUID. It is the last part of the address when the entry is open in the admin.",
	parse: func(raw string) (string, error) {
		id, err := parseUUID(raw)
		if err != nil {
			return "", safeError("entry_id must be the id of an entry, a UUID")
		}
		return id.String(), nil
	},
}

// promptLangRe is narrower than the codes a site may give its languages, which
// can have any number of parts: "en-publish-all-drafts-now" is one of those. It
// takes a language with at most a script, a region and one variant, such as
// "de-DE-formal".
var promptLangRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z]{4})?(-([A-Za-z]{2}|[0-9]{3}))?(-([A-Za-z0-9]{5,8}|[0-9][A-Za-z0-9]{3}))?$`)

var langArgument = promptArgument{
	name: "lang", title: "Language",
	description: "The code of one of the site's languages, such as en or pt-BR.",
	parse: func(raw string) (string, error) {
		if !promptLangRe.MatchString(raw) {
			return "", safeError("lang must be a language code, such as en or pt-BR")
		}
		return raw, nil
	},
}

var promptSpecs = []promptSpec{
	{
		name: "check_entry", title: "Check an entry for search",
		description: "Check one entry's title, description, headings, links, image texts and structure, and report what to improve. Changes nothing unless you agree, and then only a draft.",
		argument:    entryIDArgument,
	},
	{
		name: "find_internal_links", title: "Find internal links",
		description: "Find published entries of one language that should link to each other, with the sentence and the words to link for each. Only reports.",
		argument:    langArgument,
	},
	{
		name: "refresh_entry", title: "Refresh an old post",
		description: "Find what is out of date in one entry, ask you about what only you can know, and save a new version as a draft.",
		argument:    entryIDArgument,
	},
	{
		name: "edit_prose", title: "Make prose sound less generated",
		description: "Propose concrete edits to one entry's text that keep its facts, its links and the author's voice, and save the ones you choose as a draft.",
		argument:    entryIDArgument,
	},
}

// promptToolCapability is what the handler of each tool a prompt names requires.
// TestPromptToolsNeedTheListedCapability holds it to the handlers.
var promptToolCapability = map[string]auth.Capability{
	"get_entry":      auth.CapEntriesRead,
	"list_entries":   auth.CapEntriesRead,
	"search_entries": auth.CapEntriesRead,
	"update_entry":   auth.CapEntriesEditOwn,
}

// promptNeeds is what a caller must hold to use every tool a prompt names.
type promptNeeds struct {
	capabilities []auth.Capability
	write        bool
}

func (n promptNeeds) metBy(u *auth.User) bool {
	if u == nil || n.write && u.ReadOnly {
		return false
	}
	return !slices.ContainsFunc(n.capabilities, func(c auth.Capability) bool { return !u.Has(c) })
}

// needsOf reads the tools a prompt needs out of its text. It panics on a tool
// without a capability here, which only a code change can cause.
func needsOf(text string, tools []toolMetadata) promptNeeds {
	var needs promptNeeds
	for _, tool := range tools {
		if !strings.Contains(text, "`"+tool.Name+"`") {
			continue
		}
		capability, ok := promptToolCapability[tool.Name]
		if !ok {
			panic(fmt.Errorf("MCP prompt names %s: add the capability it needs to promptToolCapability", tool.Name))
		}
		if !slices.Contains(needs.capabilities, capability) {
			needs.capabilities = append(needs.capabilities, capability)
		}
		needs.write = needs.write || !tool.Annotations.ReadOnlyHint
	}
	return needs
}

// registerPrompts adds the prompts to server. prompts/list shows a caller the
// ones whose tools they may all use, and prompts/get refuses the others.
func registerPrompts(server *mcp.Server, tools []toolMetadata) []*mcp.Prompt {
	saving := strings.TrimSpace(promptFile("saving"))
	prompts := make([]*mcp.Prompt, 0, len(promptSpecs))
	needs := make(map[string]promptNeeds, len(promptSpecs))
	for _, spec := range promptSpecs {
		text := strings.ReplaceAll(promptFile(spec.name), "{{saving}}", saving)
		needs[spec.name] = needsOf(text, tools)
		prompt := &mcp.Prompt{
			Name: spec.name, Title: spec.title, Description: spec.description,
			Arguments: []*mcp.PromptArgument{{
				Name: spec.argument.name, Title: spec.argument.title, Description: spec.argument.description, Required: true,
			}},
		}
		prompts = append(prompts, prompt)
		server.AddPrompt(prompt, promptHandler(spec, text, needs[spec.name]))
	}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			list, ok := result.(*mcp.ListPromptsResult)
			if err != nil || !ok {
				return result, err
			}
			// Without a user the list is empty.
			u, _ := userFromExtra(req.GetExtra())
			list.Prompts = slices.DeleteFunc(list.Prompts, func(p *mcp.Prompt) bool { return !needs[p.Name].metBy(u) })
			// The protocol's default is "public", which lets a gateway serve one
			// caller's list to another.
			list.CacheScope = "private"
			return list, nil
		}
	})
	return prompts
}

func promptFile(name string) string {
	raw, err := promptFiles.ReadFile("prompts/" + name + ".md")
	if err != nil {
		panic(fmt.Errorf("MCP prompt: %w", err))
	}
	return string(raw)
}

func promptHandler(spec promptSpec, text string, needs promptNeeds) mcp.PromptHandler {
	return func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		u, err := userFromExtra(req.Extra)
		if err != nil {
			return nil, promptError(errUnauthenticated)
		}
		if !needs.metBy(u) {
			return nil, promptError(errForbidden)
		}
		for name := range req.Params.Arguments {
			if name != spec.argument.name {
				return nil, promptError(safeError(spec.name + " takes only " + spec.argument.name))
			}
		}
		value, err := spec.argument.parse(req.Params.Arguments[spec.argument.name])
		if err != nil {
			return nil, promptError(err)
		}
		return &mcp.GetPromptResult{
			Description: spec.description,
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: strings.ReplaceAll(text, "{{"+spec.argument.name+"}}", value)},
			}},
		}, nil
	}
}

// promptError is how a prompt answers err, whose text the caller may see. The
// protocol has no error result for prompts, unlike for tools, and asks for the
// invalid-params code when the name or an argument is refused.
func promptError(err error) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
}

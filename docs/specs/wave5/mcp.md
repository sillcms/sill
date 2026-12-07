# MCP server on the admin port (#61)

An MCP server so agents (Claude Code, Codex, Devin and others) can manage content with the same tokens and capabilities as the admin API. It runs on the admin port (`:8795`), which stays private; publishing a server card on the public site waits for the owner's decision on public APIs (#103).

## Build

- Dependency allowed: `github.com/modelcontextprotocol/go-sdk` (the official SDK), latest release. Read its docs (`mcp.NewServer`, `Server.AddTool` or `mcp.AddTool`, `mcp.NewStreamableHTTPHandler`, `ToolAnnotations`) before writing code.
- New package `api/internal/mcpserver`. Mount the Streamable HTTP handler at `/mcp` on the admin app (Fiber can mount a `net/http` handler through its adaptor). Auth: `Authorization: Bearer cms_...` resolved by the existing `auth.Store.ResolveToken`; a missing or bad token gets 401 before any MCP traffic. Every tool checks the same capability its admin route requires (`auth.Require`'s capability list) and calls the same store methods as the admin handlers, so validation, revisions, cache tags and the deploy notifier behave identically. No SQL in this package.
- Tools (input schemas as JSON Schema objects, outputs as JSON text):
  - Read-only (`ReadOnlyHint: true`): `list_entries` (type, lang, status, limit clamped like the API), `get_entry`, `list_terms`, `list_menus`, `get_menu`, `list_redirects`, `list_media`, `list_revisions`.
  - Writes: `create_entry`, `update_entry`, `publish_entry`, `unpublish_entry`, `set_entry_terms`, `create_redirect`, `restore_revision`.
  - Destructive (`DestructiveHint: true`): `delete_entry`, `delete_redirect`. Media upload is left out.
  - Each tool's description says what it changes on the public site.
- Errors: a tool returns an MCP tool error with the same safe message the API would send; internal errors are logged, never returned.
- `docs/guides/mcp.md`: how to connect Claude Code and Codex to `http://localhost:8795/mcp` with a token, the tool list with the capability each needs, and that the endpoint is private.
- Tests: an in-process client (the SDK's in-memory transport or an `httptest` server) lists tools and checks their annotations; with `TEST_DATABASE_URL`, an author token can create and update its own entry but cannot `delete_entry` someone else's, and `publish_entry` purges the same cache tags as the admin route.

This adds a dependency, so the owner merges it.

## Done when

`claude mcp add` (or a test client) can list and call the tools with a token, capability checks match the admin API, and `scripts/check.sh` passes.

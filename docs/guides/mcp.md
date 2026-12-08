# Connect agents over MCP

Connect Claude Code, Codex or another MCP client to the CMS content tools. The server uses streamable HTTP at `http://localhost:8795/mcp` on the admin API listener (`LISTEN_ADDR`, default `:8795`).

The endpoint is private. Do not expose the admin API port on the public internet; the public front door does not serve `/mcp`. Use a token whose role has only the capabilities the agent needs.

## Get a token

Create a user with `cms user create` as shown in the [README](../../README.md), or create a token for an existing user with `POST /api/v1/admin/tokens`. The plaintext `cms_...` token is shown once.

Set it in the shell that starts the MCP client:

```sh
export GOCMS_TOKEN='cms_replace_with_the_printed_token'
```

## Connect Claude Code

Register the server with an authorization header:

```sh
claude mcp add --transport http gocms http://localhost:8795/mcp \
  --header "Authorization: Bearer $GOCMS_TOKEN"
```

Check the registration with `claude mcp list`. Inside Claude Code, use `/mcp` to inspect the connection and available tools.

## Connect Codex

Codex reads the token value from the environment variable whose name is stored in its configuration:

```sh
codex mcp add gocms \
  --url http://localhost:8795/mcp \
  --bearer-token-env-var GOCMS_TOKEN
```

Check the registration with `codex mcp list`. Inside Codex, use `/mcp` to inspect the connection and available tools.

## Tools and capabilities

Every tool applies the same capability check and entry ownership rule as its admin API route. Entry reads are limited to the caller's own entries unless the caller has `entries:edit_any`; writes use the matching edit, publish or delete ownership rule. Contributors can edit and delete only their own drafts.

| Tool | Capability | Effect |
| --- | --- | --- |
| `list_entries` | `entries:read` | Lists entries; optional `type`, `lang`, `status` and `limit` filters |
| `get_entry` | `entries:read` | Reads one entry |
| `list_terms` | `terms:manage` | Lists categories and tags |
| `list_menus` | `menus:manage` | Lists menus |
| `get_menu` | `menus:manage` | Reads one menu |
| `list_redirects` | `redirects:manage` | Lists managed redirects |
| `list_media` | `media:upload` | Lists uploaded media; media upload is not available over MCP |
| `list_revisions` | `entries:read` | Lists revision metadata for one entry |
| `create_entry` | `entries:create` | Creates a draft; the public site changes after the entry is published |
| `update_entry` | `entries:edit_own` | Replaces entry fields; on a published entry the change goes to its working draft and the public site is unchanged. Optional `expected_version` (from `get_entry`) refuses the save if the entry changed since |
| `publish_entry_draft` | `entries:publish_own` | Makes a published entry's working draft live and purges its pages. Optional `expected_version` |
| `publish_entry` | `entries:publish_own` | Publishes an entry and purges its affected pages |
| `unpublish_entry` | `entries:publish_own` | Returns an entry to draft and removes it from public pages |
| `set_entry_terms` | `entries:edit_own` | Replaces an entry's categories and tags; published term archives refresh |
| `create_redirect` | `redirects:manage` | Creates a redirect used by the public front door |
| `restore_revision` | `entries:edit_own` | Restores revision content into its entry (into the working draft when the entry is published) |
| `delete_entry` | `entries:delete_own` | Deletes an entry and its public pages |
| `delete_redirect` | `redirects:manage` | Deletes a redirect rule |

Read-only tools carry the MCP `ReadOnlyHint` annotation. `delete_entry` and `delete_redirect` carry `DestructiveHint`. Tool errors use the same safe messages as the admin API; internal errors are logged on the server and returned only as `internal error`.

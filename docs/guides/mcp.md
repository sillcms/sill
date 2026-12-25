# Connect agents over MCP

Connect Claude Code, Codex or another MCP client to the CMS content tools. The server uses streamable HTTP at `http://localhost:8795/mcp` on the admin API listener (`LISTEN_ADDR`, default `:8795`).

The endpoint is private. Do not expose the admin API port on the public internet; the public front door does not serve `/mcp`. Use a token whose role has only the capabilities the agent needs.

Send one call per request. A request with a list of calls, which only protocol version 2025-03-26 allows, gets `400`.

## Get a token

Create a user with `sill user create` as shown in the [README](../../README.md), or create a token for an existing user with `POST /api/v1/admin/tokens`. The plaintext `cms_...` token is shown once.

Set it in the shell that starts the MCP client:

```sh
export SILL_TOKEN='cms_replace_with_the_printed_token'
```

## Connect Claude Code

Register the server with an authorization header:

```sh
claude mcp add --transport http sill http://localhost:8795/mcp \
  --header "Authorization: Bearer $SILL_TOKEN"
```

Check the registration with `claude mcp list`. Inside Claude Code, use `/mcp` to inspect the connection and available tools.

## Connect Codex

Codex reads the token value from the environment variable whose name is stored in its configuration:

```sh
codex mcp add sill \
  --url http://localhost:8795/mcp \
  --bearer-token-env-var SILL_TOKEN
```

Check the registration with `codex mcp list`. Inside Codex, use `/mcp` to inspect the connection and available tools.

## Tools and capabilities

Every tool applies the same capability check and entry ownership rule as its admin API route. Entry reads are limited to the caller's own entries unless the caller has `entries:edit_any`; writes use the matching edit, publish or delete ownership rule. Contributors can edit and delete only their own drafts. Tools that write count against the caller's [`ENTRY_SAVE_RATE`](../reference/configuration.md), together with saves in the admin; past it they answer an error that asks to try again in a minute.

| Tool | Capability | Effect |
| --- | --- | --- |
| `list_entries` | `entries:read` | Lists entries; optional `type`, `lang`, `status` and `limit` filters |
| `search_entries` | `entries:read` | Full-text search over titles and bodies, best match first, in any status but trash. `query` is required; optional `lang`, `mode` (only `keyword` for now) and `limit` (default 20, max 100). Each result has `id`, `title`, `lang`, `status`, a short `snippet` and `rank` |
| `get_entry` | `entries:read` | Reads one entry |
| `list_terms` | `terms:manage` | Lists the terms of the site's taxonomies: categories, tags and any other the site declares. Optional `taxonomy`, `lang`, `limit` and `offset` |
| `list_menus` | `menus:manage` | Lists menus |
| `get_menu` | `menus:manage` | Reads one menu |
| `list_redirects` | `redirects:manage` | Lists managed redirects |
| `list_media` | `media:upload` | Lists uploaded media; media upload is not available over MCP |
| `list_revisions` | `entries:read` | Lists revision metadata for one entry |
| `create_entry` | `entries:create` | Creates a draft; the public site changes after the entry is published |
| `update_entry` | `entries:edit_own` | Replaces entry fields; on a published entry the change goes to its working draft and the public site is unchanged. Optional `expected_version` (from `get_entry`) refuses the save if the entry changed since |
| `publish_entry_draft` | `entries:publish_own` | Makes a published entry's working draft live and purges its pages. Optional `expected_version`. While the site's `require_approval` setting is on and the entry has no approval of its current version, it is sent for review instead and the result's `status` is `pending_review` |
| `submit_entry_for_review` | `entries:edit_own` | Sends an entry, or a published entry's working draft, for editorial review. Optional `reviewer_id` (a user who may edit the entry) and `note`. Approving stays in the admin |
| `publish_entry` | `entries:publish_own` | Publishes an entry and purges its affected pages. While the site's `require_approval` setting is on and the entry has no approval of its current version, it is sent for review instead and the result's `status` is `pending_review` |
| `unpublish_entry` | `entries:publish_own` | Returns an entry to draft and removes it from public pages |
| `set_entry_terms` | `entries:edit_own` | Replaces an entry's categories, tags and other terms, each in a taxonomy that covers the entry's type; published term archives refresh |
| `create_redirect` | `redirects:manage` | Creates a redirect used by the public front door |
| `restore_revision` | `entries:edit_own` | Restores revision content into its entry (into the working draft when the entry is published) |
| `delete_entry` | `entries:delete_own` | Deletes an entry and its public pages |
| `delete_redirect` | `redirects:manage` | Deletes a redirect rule |

Read-only tools carry the MCP `ReadOnlyHint` annotation. `delete_entry` and `delete_redirect` carry `DestructiveHint`. Tool errors use the same safe messages as the admin API; internal errors are logged on the server and returned only as `internal error`.

## Structured output

Every tool declares an `outputSchema` in `tools/list` and returns its result as `structuredContent`. The result is always an object with one `data` field: the entry, menu, redirect or list the tool read or changed, or `{"deleted": true}` from a delete. Ids are UUID strings; entries carry `id`, `slug`, `status`, `version` and `translation_group`. A list with no results is `null`. The same JSON is also sent as a text block, so clients that predate structured output read the same shape.

The schemas are what a code-mode client turns into typed function declarations, so an agent can write one script that chains calls instead of calling tools one turn at a time. This script, using the [TypeScript MCP SDK](https://github.com/modelcontextprotocol/typescript-sdk), removes a `Draft: ` prefix from English post titles. It reads each entry's `version` and passes it back as `expected_version`, so an entry someone else edited in the meantime is refused instead of overwritten:

```ts
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StreamableHTTPClientTransport } from "@modelcontextprotocol/sdk/client/streamableHttp.js";

const client = new Client({ name: "retitle-drafts", version: "1.0.0" });
await client.connect(
  new StreamableHTTPClientTransport(new URL("http://localhost:8795/mcp"), {
    requestInit: { headers: { Authorization: `Bearer ${process.env.SILL_TOKEN}` } },
  }),
);

async function call(name: string, args: Record<string, unknown>) {
  const result = await client.callTool({ name, arguments: args });
  if (result.isError) throw new Error(JSON.stringify(result.content));
  return (result.structuredContent as { data: any }).data;
}

const prefix = "Draft: ";
const posts = (await call("list_entries", { type: "post", lang: "en", q: prefix, limit: 100 })) ?? [];
for (const { id } of posts) {
  const entry = await call("get_entry", { id });
  if (!entry.title.startsWith(prefix)) continue;
  const saved = await call("update_entry", {
    id,
    type: entry.type,
    slug: entry.slug,
    lang: entry.lang,
    title: entry.title.slice(prefix.length),
    body: entry.body,
    seo: entry.seo,
    publish_at: entry.publish_at,
    expected_version: entry.version,
  });
  console.log(saved.slug, saved.status, saved.version);
}
await client.close();
```

On a published entry `update_entry` saves to the working draft; chain `publish_entry_draft` with the returned `version` to make it live. On an entry [that goes live later](../reference/api.md#entries-that-go-live-later) `update_entry`, `set_entry_terms` and `restore_revision` answer `forbidden` unless the token may also publish the entry. Changing only `translation_status` needs just the right to edit.

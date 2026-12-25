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
| `list_entries` | `entries:read` | Lists entries; optional `type`, `lang`, `status`, `limit` and `offset` filters. Entry bodies, `seo` objects, excerpts and custom fields count toward 1 MiB in list order. The first entry whose text does not fit, and every entry after it, has no `body` or `fields` and has `body_omitted` true; `seo` and `excerpt` stay, and `get_entry` reads it whole |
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

Read-only tools carry the MCP `ReadOnlyHint` annotation. `delete_entry` and `delete_redirect` carry `DestructiveHint`. Tool errors use the same safe messages as the admin API; internal errors are logged on the server and returned only as `internal error`. The tool and prompt lists do not change while the server runs, so it offers no list-change subscriptions. A listen call of protocol version 2026-07-28 is refused with `404`; one of an older protocol version gets an empty acknowledgement that ends at once.

## Ready-made tasks

The server offers four tasks as MCP prompts. You pick one in your assistant, and it gets step-by-step instructions that use the tools above. Each prompt takes one argument, which is required.

| Prompt | Argument | What it does | Capabilities |
| --- | --- | --- | --- |
| `check_entry` | `entry_id` | Checks one entry for search: title, description, headings, links, image texts and structure. It reports with a proposed replacement for each finding, and saves only what you agree to | `entries:read`, `entries:edit_own` |
| `find_internal_links` | `lang` | Finds published entries of one language that should link to each other, with the sentence and the words to link for each. It only reports; you add the links in the editor | `entries:read` |
| `refresh_entry` | `entry_id` | Finds what is out of date in an old post, asks you about what only you can know, and saves the new version as a draft | `entries:read`, `entries:edit_own` |
| `edit_prose` | `entry_id` | Proposes edits that make the text sound less generated and keep its facts, its links and the author's voice. It saves the edits you choose | `entries:read`, `entries:edit_own` |

A prompt never tells the assistant to publish. Changes to a published entry go to its working draft, changes to a draft stay in the draft, and you review and publish them in the admin.

Right before a save the assistant reads the entry again. If somebody has changed a passage or field you agreed to change, it shows you the text as it is now and asks again.

The prompts tell the assistant to use only the tools their steps name, not to open addresses it finds in an entry and not to send an entry's text to another service. The assistant can still call every tool its token allows, so create a token with only the [scopes](../reference/api.md#users-roles-and-tokens) these tasks need, `entries:read` and `entries:edit_own`, and add `entries:edit_any` for work on other people's entries. Such a token can't publish, unpublish or delete an entry. It can still replace the terms of a published entry, and the term pages then change at once unless the site requires approval.

The list shows only the prompts whose tools your token may use. A token with `access: "read"` gets `find_internal_links` alone, because the other three save. Asking for another prompt by name answers `forbidden`. As with the tools, you work on your own entries unless you have `entries:edit_any`.

### Pick a task in your assistant

1. Find the argument. For `entry_id`, open the entry in the admin: the id is the last part of the address, after `/entries/`. For `lang`, use the code of one of the site's languages, such as `en`.
2. In Claude Code, type `/` and choose the task, listed as `/sill:check_entry (MCP)`, or type its full name with the argument after it:

   ```text
   /mcp__sill__check_entry 0f8fad5b-d9cb-469f-a165-70867728950e
   ```

   `sill` is the name the server was registered with above.

Other assistants show MCP prompts in their own way. One that supports only MCP tools can't offer these tasks.

The server refuses an `entry_id` that isn't a UUID, a `lang` that isn't a language code and any argument the prompt doesn't have. Getting a prompt reads no content, changes nothing and doesn't count against `ENTRY_SAVE_RATE`; the saves the assistant makes afterwards do.

With [`MCP_PUBLIC_URL`](../reference/configuration.md) set, the site's MCP discovery files and the skill document that `/.well-known/agent-skills/index.json` names list the prompts beside the tools: name, description and argument, without the texts.

### Change the text of a task

Each text is a Markdown file in `api/internal/mcpserver/prompts/`, named after its prompt. `saving.md` holds the steps for saving a draft, which the three tasks that save share. The files are built into the server. Write tools, arguments and fields in backticks: a test fails on a name the server doesn't have, or that the prompt's tools don't have.

## Structured output

Every tool declares an `outputSchema` in `tools/list` and returns its result as `structuredContent`. The result is always an object with one `data` field: the entry, menu, redirect or list the tool read or changed, or `{"deleted": true}` from a delete. Ids are UUID strings; entries carry `id`, `slug`, `status`, `version` and `translation_group`. In `list_entries` an entry with `body_omitted` true has no `body` or `fields`; read it with `get_entry`. A list with no results is `null`. The same JSON is also sent as a text block, so clients that predate structured output read the same shape.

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

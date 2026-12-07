# Public AGENTS.md (#111)

The agent-readiness check `agents-md` probes `/AGENTS.md` and passes on non-empty markdown that covers at least two of setup, configuration and usage. Today the site serves nothing there.

## Build

- `web/src/pages/AGENTS.md.ts`, with its logic in `web/src/lib/agentsmd.ts` and unit tests. Response `text/markdown; charset=utf-8`, cache tags `site` plus `list:page:<lang>` and `list:post:<lang>` for every active language.
- Content, generated from what the site really serves (never list a URL the site does not answer):
  1. `# <site name>` and one line on what the site is (`SITE_DESCRIPTION` when set, else the home page's SEO description; `llms.ts` already resolves this if task llms has landed, so reuse it).
  2. `## Setup`: no account or key is needed to read; which languages exist and their URL prefixes.
  3. `## Usage`: how to get content as markdown (the `.md` mirror of any page, `Accept: text/markdown`), `/llms.txt`, `/llms-full.txt`, `/sitemap.md`, `/sitemap-index.xml`, and one worked example per format with a real path from the site.
  4. `## Configuration`: the site's AI usage policy as the `SITE_AI_*` settings resolve it (the same values `robots.txt` and the `Content-Signal` line use; read them from the module that builds robots.txt, do not re-parse env vars), and that `robots.txt` is the authority.
- Static build writes `AGENTS.md` too. Check the front door serves `/AGENTS.md` with the markdown content type in both modes and that the markdown Accept negotiation leaves it alone.
- `docs/guides/` gets a short note on what the file contains and where its values come from.

## Done when

`curl -i localhost:8080/AGENTS.md` returns 200 markdown in server and static mode, unit tests cover each section and a site with one language and with two, and `scripts/check.sh` passes.

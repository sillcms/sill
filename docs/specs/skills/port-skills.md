# Task: port three EmDash skills to this CMS

EmDash (MIT, copyright 2026 Cloudflare Inc.) ships agent skills for moving WordPress sites and for building sites. Their sources are in `docs/specs/skills/emdash-src/`. Write this CMS's versions in `skills/`, following the format and voice of the skills already there (read `skills/README.md`, `skills/reviewing-changes/SKILL.md` and `skills/writing-cms-docs/SKILL.md` first, and follow `writing-cms-docs` while writing).

Everything you write must describe this repository as it is. Check each claim against the code: `api/internal/` (content, redirects, terms and menus if present, media, scheduler, sitecache), the migrations, `web/src/` (pages, layouts, `lib/cms.ts`, themes), `README.md`, `docs/adr/0001-*` and the spec at `docs/specs/`. Where EmDash has a feature this CMS does not have yet (plugins, custom content types, widgets, settings, comments, search), say plainly that it is not built yet and name the GitHub issue area ("Plugins" epic, "Content features" epic) instead of inventing an API.

## 1. `skills/building-cms-site/` (from `building-emdash-site`)

How an agent adds or changes public site features: the content model (entries, languages and translation groups, Portable Text bodies, SEO fields), reading content in Astro through `web/src/lib/cms.ts` and the public API, URL rules (`entryPath`, language prefixes), cache tags each page must send (`X-Cache-Tags`) and how a publish purges them, themes in the registry at `web/src/themes/index.ts`, with each theme in `web/src/themes/<key>/`, the static export mode, and how to verify (check script, front door cache hit then purge). Keep `SKILL.md` under about 150 lines; put detail in `references/` files.

## 2. `skills/wordpress-theme-port/` (from `wordpress-theme-to-emdash`)

Port a WordPress theme's design and templates to this CMS's Astro site. Keep the source skill's structure (evidence order, plan, phases, verification, licensing) and phase files, rewriting every EmDash-specific step for this stack. Rewrite `references/concept-mapping.md` for this CMS: template hierarchy to Astro routes in `web/src/pages/`, post types to entry types, taxonomies to terms, menu locations to menus, customizer to theme tokens and env settings, widgets and shortcodes to "not built yet" or Astro components.

## 3. `skills/wordpress-plugin-port/` (from `wordpress-plugin-to-emdash`)

Decide where each piece of a WordPress plugin's behavior goes in this CMS: content model, Go API module, River job, Astro component, or (later) a sandboxed plugin. Rewrite the responsibility table for this stack. Keep the data-movement and verification sections.

## Finish

- Add the three skills to the table in `skills/README.md` and to its Origin section.
- Delete `docs/specs/skills/emdash-src/` in your final commit.
- Run `git diff --check` and check every relative link in the new files resolves.
- Commit.

When you finish, your final message is EXACTLY these five lines, nothing before them:
OUTCOME: <done | partial | blocked> - <one sentence on what changed>
PROOF: <the command(s) you ran and their result, or the file/PR that shows it>
RISK: <what could still be wrong, or "none known">
DECISION: <the one question the owner must answer, or "none">
LINK: <PR, branch, file path or job id>
Put any longer detail in a file and give its path on LINK. Never claim "done" without PROOF.

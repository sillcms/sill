# Security policy

Sill is a CMS with sign-in, an admin API, an agent-facing OAuth and MCP surface, media uploads and a public front door. Report a suspected vulnerability privately, so it can be fixed before the details are public.

## Supported versions

Sill has no release lines yet. Reports should target the current `main` branch.

## Reporting a vulnerability

Use GitHub's private vulnerability reporting:

1. Open the repository's **Security** tab.
2. Choose **Report a vulnerability**.
3. Include the details listed below.

Keep follow-up discussion in that advisory thread. Do not open a public issue, pull request or discussion with exploitable details. A public issue may ask only where to send a report or how one is going.

## What to include

- the affected part: the front door and page cache, the admin API, the admin app, OAuth or MCP, sign-in (passwords, two-step verification, passkeys, sessions, API tokens), media, webhooks, a theme or the static export;
- the commit, configuration and deploy mode (live or static, Docker or Railway, local or S3-compatible storage);
- steps to reproduce or a minimal proof of concept;
- the impact, and which role or token the attacker needs, if any;
- logs, requests and responses with tokens, cookies and passwords removed.

## Scope

In scope, for example:

- bypassing authentication or a role or capability check in the admin API, OAuth or MCP;
- reading drafts, scheduled or private content, or another user's data, without the capability for it;
- session, API token, recovery code or OAuth token theft, fixation or reuse;
- SQL injection, stored cross-site scripting through content or themes, server-side request forgery through webhooks or media storage;
- a front-door route that writes data, or a cached response served to the wrong user or language;
- media uploads that keep location metadata Sill claims to strip (JPEG, PNG, WebP), or that run as code;
- default settings in the repository's Docker, compose or Railway files that leave a realistic deployment unsafe.

Usually out of scope:

- scanner output without a working reproduction;
- attacks that need an administrator account, a compromised server or a deliberately unsafe configuration;
- denial of service without a realistic path to impact;
- missing headers on a local development setup that production defaults already send;
- version disclosure, or a dependency's age without an exploitable issue (see "Dependencies" in [CONTRIBUTING.md](CONTRIBUTING.md));
- social engineering, spam and physical attacks.

## What happens next

The maintainer acknowledges a report as soon as practical, assesses its severity and keeps you updated while a fix is prepared. A fix lands on `main` with a GitHub security advisory. A dependency update that fixes an open advisory skips the usual release wait. Please do not disclose details until the fix is on `main` and the advisory is published, or until you have agreed a date with the maintainer.

## Safe harbour

Good-faith research is welcome on your own deployment or one you are authorised to test. Do not access, change or delete other people's data, do not disrupt services you do not own, and stop and report as soon as you reach sensitive information.

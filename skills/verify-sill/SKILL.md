---
name: verify-sill
description: >-
  Start an isolated Sill stack for one checkout (its own database and ports, no image builds), drive the
  admin and the public front door with exact recipes from a feature map, and keep the evidence. Use to
  prove a change to a mapped admin screen (home, entries, media, menus, terms, users, redirects, publishing) or to
  the front door's cache and redirects works before a pull request, to walk those acceptance checks, to
  reproduce an admin bug on a known baseline, or to get a dev database for a worktree (`vs env`). Do NOT
  use for black-box editor journeys run by a separate tester (ux-acceptance-coordinator), for rendering
  checks of the public theme or screens outside the map (browser-verification), or for Dockerfile and
  compose changes, which need the compose images (scripts/acceptance-stack.sh).
---

# Verify Sill

`skills/verify-sill/scripts/vs` (written `vs` below) runs one stack per checkout: the Go server and the `sill` CLI built from the checkout, the Astro renderer and the admin dev server, and one headless Chromium, against a database of its own. `features/` holds a recipe per admin area. Run `vs` from inside the checkout you are verifying.

## Launch

Needs the repository's PostgreSQL (`docker compose up -d` in the main checkout, port 5442), reached through its container `go-laravel-postgres-1` (set `VS_PG_CONTAINER` if your checkout folder has another name), plus `docker`, `go`, `bun`, `node`, `curl`, `git` and `lsof`. The first run downloads Playwright 1.65.0 and Chromium into `$TMPDIR/sill-verify/tools`.

```sh
skills/verify-sill/scripts/vs up
```

It prints `vs: ready in <n>s` and the admin, front door and API URLs, the database name and the evidence folder.

- **Database.** `cms_dev_<key>`, where `<key>` is the first 16 hex digits of the SHA-256 of the checkout's real path. Before creating it, `vs` writes `$TMPDIR/sill-verify/<key>/owner.json` naming the database and the checkout, and it drops only a database that record names for this checkout, never `cms` or a name outside `cms_dev_`. `vs up` drops and recreates it, then seeds the baseline in [features/README.md](features/README.md). `vs` connects to the `postgres` maintenance database to create and drop it, and never to `cms`.
- **Ports.** Five free ports, picked fresh each time: API, front door, Astro, admin, and Chromium's debugging port. Another program can take a port between the pick and the bind, and Astro then moves to the next port while Chromium runs without its debugging port. So `vs up` checks with `lsof` that every process listening on each port belongs to the server it started for that port, and fails naming the process that holds it if not. It runs that check before reporting any server as not ready too, because a server that lost its port usually fails readiness first. Run `vs up` again: the failed start has cleaned up, and the ports are picked fresh.
- **No image builds.** `go build` and `bun install --frozen-lockfile` reuse Go's build cache and Bun's package cache, so a stack starts in seconds. Measured on an Apple-silicon laptop: 8 to 11 seconds for a checkout that had started before, 16 to 23 seconds with a second stack running, and 19 seconds for the first start of a new worktree, `bun install` included.
- **Ready** means the API's `/readyz` answers, the admin's `/login` answers, Chromium answers, the seed finished and the front door served `/`.
- **Two checkouts** each get their own stack; they share only the PostgreSQL server.

It runs the server with `APP_ENV=development`, the local media driver and the memory page cache, from the stack folder, so no `.env` from the checkout is read. The deploy images are not used: a change to a Dockerfile, `docker-compose.yml` or the image build needs `scripts/acceptance-stack.sh`.

For a dev server outside `vs up`, take this checkout's database and free ports instead of the shared `cms` database:

```sh
eval "$(skills/verify-sill/scripts/vs env)"
cd api && go run ./cmd/server
```

`vs env` creates `cms_dev_<key>` if it is missing. `vs up` and `vs down` drop it, so don't keep data there. With a stack up, `vs env` prints the stack's own database and ports, so a server you start fails to bind; run `vs down` first to run your own.

## Doctor

```sh
skills/verify-sill/scripts/vs doctor
```

Changes nothing in the stack, but signs in as `admin@verify.test` on every run, which counts toward the login limit (20 per 15 minutes, see features/users.md). It checks that every process `vs up` started is still running with the expected command (`./server`, `bun`, Chromium), the database recorded in `run.json` is a `cms_dev_` database, the stack was built from the current `HEAD`, `/readyz`, the admin and the front door answer, and `admin@verify.test` can sign in. Run it before the first drive and after any drive that failed. Never drive a stack that `vs up` did not start. When doctor fails, `vs down` and `vs up`.

## Drive

`vs drive <command>` acts on one browser page that stays open between commands, so a form filled by one command is still filled for the next. Every command prints one JSON line and appends it to `steps.log` in the evidence folder, with passwords, tokens, secrets and keys in the command, `--body` and the result replaced by `[redacted]` (stdout keeps them); a failure prints `{"error": ...}` and exits 1.

```text
open <path> [--as admin|editor|author|signed-out] [--site] [--no-js]   admin path, or a front-door path with --site; --no-js turns script execution off until the next open
click  --role <role> --name "<accessible name>" [--nth <n>]
fill   --role <role> --name "<name>" --value "<text>"
select --role combobox --name "<name>" --option "<option>"    native select or the admin's listbox
press  --key <key>                                            Enter applies a search box
upload --label "<button or input name>" --file <path>
expect --role <role> --name "<name>" [--text "<text>"] [--absent]
expect --text "<visible text>" [--absent]
snapshot --path <file>                                        ARIA snapshot, under the evidence folder
shot     --path <file> [--mobile] [--dark]                    1440x900 page, or 390x844 with --mobile
api  GET|POST|PUT|DELETE <path> [--as <role>] [--body <json>] [--out <file>]
http GET|HEAD <path> [--out <file>]                           front door: status, location, rendered, cache-control, title
totp                                                          fill the authenticator code field from the saved setup key
passkey-register --name <name>                                add a passkey with a virtual authenticator (Chromium only)
save-session --as <role>                                      store the browser's session for later api --as <role>
```

Names match exactly. Find them in an ARIA snapshot, never from CSS classes. `--timeout <ms>` (default 10000) changes how long a command waits. `api` calls the admin or public API with a session for `--as` (default `admin`). `http` reports `rendered: true` when the request reached Astro, which means it missed the page cache.

Pick the recipes to run with `vs affected` (see Helpers), then follow each feature file's "Driving it with verify-sill" section.

## Evidence

Everything goes under `$TMPDIR/sill-verify/<key>/evidence/`: `steps.log`, and the snapshots, screenshots and `--out` files at the paths you give, one folder per feature (`media/list.png`). Paths are relative to the evidence folder; an absolute path or `..` is refused. `--out` files are redacted like `steps.log`. `vs down` keeps it.

- Drive the user's path in the admin. An API write in place of a UI step is not proof of the UI.
- Capture the state after each action, not only the last screen.
- Check each write a second way: `api GET` or `http`.
- An entry point you did not drive is reported as skipped.
- Open every screenshot before counting it.

## Cleanup

```sh
skills/verify-sill/scripts/vs down
```

Stops only the processes in the stack's `run.json`: each server runs in its own process group, and `vs down` stops a group only when its leader's start time still matches the one recorded, so a reused PID is left running. Start times are compared in UTC, so a different `TZ` for `vs down` doesn't matter. A `run.json` written before start times were recorded has none: `vs down` stops none of its live servers, prints each as `vs: run.json records no start time for pid N`, keeps `run.json` and the database, and exits 1 with what to do. Check each PID with `ps -p <pid> -o command=`, stop each one that is this stack's server and its descendants with the recursive `killtree` command the message prints, then delete `run.json` with the `rm` command the message prints and run `vs down` again. In the normal case `vs down` then drops `cms_dev_<key>` when `owner.json` records it for this checkout, deletes the stack folder (binaries, logs, media, browser profile) and prints the evidence path. Without that record it leaves the database in place and exits 1. Copy a log you need out of the stack folder first. A failed `vs up` cleans up after itself: it stops what it started, drops its database, removes the stack folder and keeps the logs in `$TMPDIR/sill-verify/<key>/failed-up/`.

## Helpers

```sh
skills/verify-sill/scripts/vs affected origin/main [HEAD]
```

Prints the IDs of the features whose `sources:` globs match a file changed between the two refs, or `(no mapped feature)`.

`bun test skills/verify-sill/scripts` checks the feature files' shape and that every admin route file is mapped or listed as not mapped yet. `scripts/check.sh` does not run it yet, so run it by hand until a follow-up wires it in.

## Who uses it

- **Builders.** Before running a server in a worktree, `eval "$(vs env)"`. Before opening a pull request that changes a mapped admin screen or the front door: `vs up`, `vs affected origin/main`, drive those features' recipes, `vs down`, and put the evidence path in the pull request.
- **qa-lead (intended).** qa-lead.md governs until a follow-up changes it to use this skill; then it runs, from a worktree at the pull request's head: `vs up`, `vs doctor`, then for each acceptance check the recipe of the feature it touches; the `Proof` step of every other affected feature as a regression pass; `vs down`. A check no recipe covers is driven by hand and reported as `map gap: <feature>`. The report adds one line: `Map drift: <feature: what the map said / what the app does>` or `none`.

## Keeping the map current

- **When the admin changes on purpose,** the pull request that changes it updates the feature file in the same commit: names, steps and Gotchas, and `last-verified` once driven. A new admin screen gets a feature file or a line under "Not mapped yet"; `bun test skills/verify-sill/scripts` fails otherwise (run it by hand, see Helpers).
- **When a recipe fails,** decide which side is wrong. If the app changed on purpose, fix the recipe. If the app is broken, report the bug with the failing step and its evidence, and leave the recipe as it is. Never change a recipe so that broken behavior passes.
- **A maintenance pass** (after each wave of merges, or weekly) drives every feature file on a fresh stack, sets `last-verified`, and ships one pull request limited to `skills/verify-sill/` with the corrections it proved. Product bugs it finds become issues. Its outcome is `clean`, `changed` or `blocked`.

---
name: sill-cli
description: >-
  Operate Sill's `sill` command-line tool against a PostgreSQL database: create users, print reset
  links, list and import users, change roles, and list, export or import entries. Use when a task
  names `sill user`, `sill users`, `sill entries`, WordPress user JSON import, entry JSONL
  export or import, or `DATABASE_URL`. Do NOT use for routine content editing covered by the
  admin API or MCP server, for starting an isolated verification stack (verify-sill), or for upgrading a
  running install (upgrading-sill).
---

# Use the sill CLI

The `sill` CLI is an operations tool for user bootstrap, WordPress user import, and entry export and import. It covers only the commands in this skill. For entry editing, publishing, media, terms, menus, redirects, revisions, tokens, settings and other administration, use the admin API in [docs/reference/api.md](../../docs/reference/api.md) or the MCP server in [docs/guides/mcp.md](../../docs/guides/mcp.md).

The examples write `sill`. In a source checkout, run it from `api/` as `go run ./cmd/sill`; for example:

```sh
cd api
go run ./cmd/sill users list
```

Check the installed commands before relying on memory:

```sh
sill --help
sill entries import --help
```

Help is printed on stderr. Bare `sill --help` prints the command list but is treated as a usage error; a subcommand's `--help` exits 0. Treat differences between this skill and the installed `--help` output as a reason to read `api/cmd/sill` and `api/internal/cli` before acting.

## Database selection

The CLI talks to PostgreSQL directly. It does not call a running API server, so the API can be stopped while these commands run. Apart from help output and `entries import --dry-run`, every command connects to the database to do its work, and that connection applies pending migrations first; even a list or export can therefore write migration state.

Run the CLI from the same commit as the server that uses the database. If the checkout is newer, stop: any connecting command, a list included, would migrate the database while the old server keeps running against it, and migrations are forward-only. That is an upgrade: follow the `upgrading-sill` skill first.

`DATABASE_URL` selects the database. Before reading it, the executable tries to load `../.env` and then `.env`, both relative to the process working directory. Missing files are ignored. Variables already present in the process environment are not replaced, and because `../.env` is loaded first, a variable it sets wins over the same variable in `.env`. Running from `api/` therefore picks up the repository-root `.env`; an `api/.env` fills only variables not already set by the shell or the root file. When the binary runs from another directory, those two relative paths are resolved from that directory instead.

The `entries` commands other than `import --dry-run` also load the full server configuration, so an invalid value such as `PUBLISHERS`, `MEDIA_DRIVER` or `SITE_URL` in that environment fails them with `sill: config: ...`. `SITE_URL` from the same environment goes into the webhooks queued for a published import.

Never print `DATABASE_URL` in chat or copy it into a commit, issue or pull request: it commonly contains a password. Before any command that connects, and especially before a write, confirm the target host and database name without exposing credentials, using the same environment the command will receive. If the target is not the database named or implied by the task, stop.

## Safety rules

- `sill user create` prints a plaintext API token once, on its `token:` line; only the token hash is stored. `sill user reset-link` prints a reset URL whose fragment carries a secret token. Never paste API tokens or reset links into chat, commits, issues, pull requests or committed files. Do not echo the secret output back to the user; use a user-approved secret store or another private handoff, and quote only non-secret fields such as `user_id` and `email` when reporting.
- These commands have no interactive confirmation prompt. An import or role change is authorized only for the instance the user placed in scope.
- Before `users import`, run `users list` against the same database and inspect the JSON input. There is no user-import dry run.
- Before `entries import`, run `entries import --dry-run <file.jsonl>`. The dry run validates the file without opening the database, so it does not check configured languages, slug conflicts, reserved paths or cover media. Use `entries list` or a fresh `entries export` against the same database to confirm the target.
- Before `user set-role`, run `users list` against the same database and verify the account's current role and email address.
- A successful read or dry run does not authorize a write to a different database. Repeat the target check if the shell, working directory or `.env` file changes.

## User commands

### `sill user create --email <email> --name <name> --role <administrator|editor|author|contributor|key of a custom role>`

Creates one user and a bootstrap API token that acts with that user's role capabilities. All three flags are required; the command takes no positional arguments. Choose the least powerful role that can do the work. The key of a custom role is the `key` in `GET /api/v1/admin/roles`; administrators make these roles in the admin.

The output contains `user_id`, `email`, `token`, and a warning that the token is not shown again. Treat the output as secret material.

### `sill user reset-link [--admin-url <url>] <email>`

Creates a password-reset token for an existing user and prints a reset URL. `--admin-url` is the base URL of the admin app; its default is the `ADMIN_URL` environment variable, or `http://localhost:5173` when that variable is empty. The link works once and expires after one hour. Issuing it replaces any earlier unused reset link for that user.

The email argument is required. Treat the printed `reset_link` as secret material.

### `sill user reset-two-factor <email>`

Removes a user's two-step verification: authenticator, recovery codes and passkeys. It ends their sessions, and their password alone starts the next sign-in. It does not check whether the setup still works. Use it only for an administrator who cannot sign in and has no other administrator to reset them under **Users** in the admin, and confirm who is asking first.

### `sill users list`

Lists users in a table with `ID`, `EMAIL`, `NAME`, `ROLE` and `CREATED_AT` columns. It has no flags and takes no arguments. Use it as the read check before importing users or changing a role.

### `sill users import <wp-users.json>`

Imports a JSON array produced on the WordPress server with:

```sh
wp user list --fields=user_login,user_email,display_name,user_pass,roles --format=json > wp-users.json
```

The command has no flags and requires exactly one file argument. The file carries password hashes, so treat it as secret material: do not paste it into chat or commit it. The command creates the users in one database transaction and skips an email that already exists, so a completed import can be run again without duplicating those accounts. For a user with several WordPress roles, it chooses the most capable matching Sill role. Accounts whose roles have no Sill equivalent, such as a subscriber, are skipped. Supported WordPress password hashes are carried over; a bcrypt hash above cost 12 is not stored, and that account needs a password reset. A hash in a format Sill cannot check fails the whole import before any user is written.

Standard output is `imported <n> users`. Standard error lists skipped existing users, skipped unmappable roles and imported users who need a reset. Read those lists before deciding the migration is complete.

### `sill user set-role <email> <administrator|editor|author|contributor|key of a custom role>`

Changes one existing user's role immediately. Both positional arguments are required; there are no flags and no dry-run form. The output prints the user's id, email and new role. Use `users list` first.

A role change signs the user out of the admin. A demotion also deletes their OAuth access and refresh tokens; API tokens remain, with their capabilities limited by the new role. If the user can no longer publish, their scheduled entries return to draft. The last active administrator cannot be demoted.

## Entry commands

### `sill entries list [--type <type>] [--lang <code>] [--status <status>] [--limit <n>]`

Lists entries in a table with `ID`, `TYPE`, `LANG`, `STATUS`, `SLUG`, `TITLE` and `UPDATED_AT` columns. Every flag is optional:

- `--type`: a declared content type, such as `post` or `page`.
- `--lang`: a configured language code.
- `--status`: `draft`, `scheduled`, `published`, `private` or `trash`.
- `--limit`: maximum rows. Zero and negative values use the default 50; values above 100 are clamped to 100.

Use this read command to check what the target database contains. It has no search, offset or all-rows option.

### `sill entries export [--lang <code>]`

Writes entries to standard output as JSON Lines: one JSON object per entry, in entry-id order. `--lang` limits the export to one configured language; without it, every language is exported. No status is excluded, trash included. Redirect standard output to a file to create an import file:

```sh
sill entries export --lang en > entries-en.jsonl
```

Check the exit code before using the file; a failed export can leave a partial file. The format carries entry content and metadata for transfer between Sill databases. It is not a whole-site backup: users, media files, term assignments, menus, redirects, settings and revisions need their own backup path.

### `sill entries import [--dry-run] <file.jsonl>`

Imports the JSON Lines format written by `entries export`; each line must contain exactly one JSON object. The file argument is required.

`--dry-run` validates the file and prints `validated <n> entries` without opening the database. It catches malformed JSON, unknown top-level entry fields, invalid values that do not depend on the target database (a repeated id, a unique value on two lines of one type and language, two values for a shared field in one translation group, a translation that clears a required shared field, and a link to an entry of another type in the file included), and the first invalid line's line number. It does not catch database-dependent problems. One of them is a unique, optional link that two lines share: a target without that file or entry drops both links, and one that has it refuses the import.

Without `--dry-run`, the command creates every entry in one transaction. If any line fails, no entries are written. Imported entries receive new ids and no author. Their type, language, slug, translation group, title, body, SEO fields, excerpt, cover reference, status, `published_at` and `publish_at` are preserved where valid. A cover reference whose media id is absent from the target library is dropped, with the affected entries listed on stderr. Custom field values (`fields`) are checked against the content model in the binary. A reference to an entry in the same file follows it to its new id; an optional link to a file or entry the target lacks is dropped and listed on stderr as `type/lang/slug fields.key`, and a link to an entry of another type fails the import. Two lines with the same `id` fail it too. A custom field with one value for all languages must match the translation already on the site, or the import fails; a translation may leave it out when its source, on the site or in the file, has it. `--dry-run` uses a source in the file, but cannot tell whether one on the site has the value. An existing entry with the same type, language and slug conflicts and fails the import. A line without `status` imports as a draft, and a `scheduled` line needs a `publish_at` in the future, so an older export whose schedules have passed fails the dry run. A schedule publishes as the user who made it, and an imported one has none: it goes back to draft when it is due unless someone schedules the entry again in the admin. The number of these entries is written to stderr.

A published import has site effects: the publish notification and outgoing `entry.published` webhooks are queued in the database for the server to process. If the site requires editorial approval, published entries cannot be imported; import them as drafts or turn `require_approval` off for the import.

## Content model commands

- `sill model check [--file <path>]` compares the content types declared in the code with `api/internal/model/model.lock.json`. It exits 1 and names each type and field whose change can hurt stored entries. When the changes are safe but the file is out of date, it names them and exits 0. It needs a checkout, not a database.
- `sill model lock [--file <path>]` writes that file: type and field keys, kinds, rules and `Was` names, sorted by key, so the same model always gives the same file. In a checkout it also writes the theme helpers in `web/src/lib/declared-fields.ts`. Run it after a model change and commit both with the change; it is also how an intended break is accepted.
- `sill model orphans` lists, per type and key, how many entries hold a custom field value the model in the binary no longer declares.
- `sill model prune` prints the same list and how many values `--yes` would remove, and changes nothing. With `--yes` it removes those values from entries, working drafts and releases for good, 100 entries at a time, and queues a publish for the published ones; after an error, run it again to remove the rest. It never touches revisions or a key a field names in `Was`. Run `orphans` first, with the version of `sill` that matches the deployed site, and take a backup.

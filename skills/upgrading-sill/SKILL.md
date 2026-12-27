---
name: upgrading-sill
description: >-
  Upgrade an existing Sill install to a newer commit or build while protecting PostgreSQL, uploaded
  media and the order in which migrations, the API and the renderer change. Use when asked to update
  a running Sill site on Docker, Railway or a host that runs the Go binary directly. Do NOT use for a
  first deploy (docs/guides/deploy-docker.md or docs/guides/deploy-railway.md), a backup or restore
  without a version change, or verifying a change in this repository (verify-sill).
---

# Upgrade Sill

A Sill upgrade changes the server and can change the database schema. The API applies the CMS and River migrations when its process starts, before it opens its listeners. Migrations are forward-only: there is no supported downgrade command and no supported way to skip one. Rolling back means restoring the pre-upgrade database and media backup, then running the previous build against that restored data. It does not mean running an older binary on the newer database.

Never edit `api/internal/db/migrations/00001_init.sql` or another migration to make startup pass, skip or reorder a migration, delete migration records, or run destructive SQL by hand to force a database into shape. When a migration fails, keep the old binary stopped, read the target binary's logs, and either fix the cause and start the target again or restore the backup.

## Plan the upgrade

1. Name the host, the current build and the target build. Sill has no build-version endpoint, so use the deployment checkout, image or provider metadata and the ref the user gave; do not guess either side. Also note whether the site is in live or static mode and one published page to check afterward.
2. Work out what changed in a clone that has both refs. Read the merged pull requests and the migration and configuration diffs:

   ```sh
   OLD=<current-ref>
   NEW=<target-ref>
   git fetch origin
   git log --format='%h %s' "$OLD..$NEW"
   git diff --name-status "$OLD..$NEW" -- api/internal/db/migrations/
   git diff "$OLD..$NEW" -- .env.example docs/reference/configuration.md
   ```

   When both refs are upstream commits, list the pull requests GitHub associates with their commits:

   ```sh
   for sha in $(git rev-list "$OLD..$NEW"); do
     gh api "repos/sillcms/sill/commits/$sha/pulls" --jq '.[].number'
   done | sort -n -u
   ```

   Read those pull requests, not only the commit subjects, and [Check before you upgrade](../../docs/api/upgrading.md#check-before-you-upgrade) at the target ref. Read every added migration file. From the two configuration files, list every new, removed or renamed setting and decide where the host must set it before the target starts.
3. If the request does not already authorize the maintenance window, live restart or redeploy, stop here and report the plan. Do not infer permission to change production.
4. Take the backup immediately before the upgrade with [Backups](../../docs/guides/backups.md): a PostgreSQL dump plus the uploaded media for the same point in time. Sill has no switch that stops editor writes: `maintenance_mode` only makes the front door answer page requests with `503`, and admin API writes continue. When no write may be lost, stop the API before the dump (`scripts/backup.sh` talks to PostgreSQL directly) and keep it stopped until the target starts. Otherwise tell the owner that writes made between the backup and the cutover are lost on a rollback. A content export is not a backup, and static-site output can be rebuilt but is not one either. On Railway, open the private PostgreSQL tunnel shown in its deploy guide before using the backup script; use the exact database service name when it is not `Postgres`. Confirm that the database backup finished and that the local `MEDIA_DIR` copy or S3 backup exists before changing the deployment. Writes made after the backup are lost if the upgrade rolls back.

## Docker host

Use these steps for the compose deployment in [Deploy to a plain Docker host](../../docs/guides/deploy-docker.md). The checkout on the host builds both images locally; `api` runs migrations, `web` does not.

1. In the deployment checkout, fetch and check out the target ref. Preserve `.env`, `compose.override.yaml` and unrelated local changes.
2. Apply the planned setting changes in `.env` by editing it. Never copy `.env.example` over it: the example does not contain the install's secrets or choices.
3. From the repository root, build and recreate the stack:

   ```sh
   docker compose --profile app up -d --build
   docker compose ps
   ```

4. Read startup problems from the services that fail:

   ```sh
   docker compose logs api
   docker compose logs web
   ```

   The `api` log is the migration log. Compose replaces the existing `api` container; do not start a second old API container or replica during the upgrade. Do not answer a migration failure by checking out the old ref and starting it again; the database may already be newer.

## Railway

Use these steps for the service layout in [Deploy to Railway](../../docs/guides/deploy-railway.md): PostgreSQL, an `api` service built from `api/Dockerfile`, and a `web` renderer built from `web/Dockerfile`. Keep `api` and `web` on the same target ref.

1. Apply new or renamed variables before the target build starts. Put server settings on `api` and renderer settings on `web`, following the tables in the guide. With the Railway CLI, use `--skip-deploys` so saving a variable does not redeploy the current build before the planned window. A change to a value the guide says is baked into the web image (`SITE_URL`, `CMS_MEDIA_URL`, `MEDIA_PUBLIC_URL` or `MEDIA_S3_PREFIX`) needs a `web` redeploy, not only a restart.
2. When the diff adds migrations, or an upgrade note that applies says to stop the old servers, stop the old API before the backup as step 4 of [Plan the upgrade](#plan-the-upgrade) describes, or get the owner's agreement that writes after the backup may be lost, and choose a deployment order that does not leave the old API accepting writes while the target API migrates. Do not push the target ref to a watched branch while the old `api` deployment is live; the push itself can start the target API. Remove the active API deployment before the target API can start. Removing the deployment also takes the public front door down until the target API is healthy, so use this order only inside the authorized maintenance window. In a linked project with the guide's service name, the CLI form is:

   ```sh
   railway down --service api --yes
   ```

   Use the install's exact service name when it is not `api`. Check in Railway that no old `api` deployment is active before you go on, and deploy the target renderer and API in the next step while the old API is down. Once the target migration run has started, do not start the old API again to restore service.
3. Deploy the target commit to both services with the source mechanism Railway already uses for them. Restarting the existing deployment, or redeploying without pulling the target source, is not an upgrade.
4. Watch the `api` deploy logs until startup finishes. Keep the health check on `/readyz` and the public domain on the front-door port `8080`, as the guide configures them. When the diff adds no migrations and no upgrade note asks for a stop, still deploy the target API and renderer close together rather than leaving them on different refs. While an old and a new API run side by side, a deploy hook delivery waiting in the queue can be called twice; keep hooks switched off or make their receiver idempotent during that overlap.

## A host running the binary directly

Use the install's existing service manager, user, working directory and paths; do not invent a new layout. Relative settings such as `MEDIA_DIR`, `BACKUP_DIR`, `STATIC_OUTPUT_DIR` and `WEB_DIR` depend on that working directory.

1. Build or obtain the target server binary without replacing the running one. From a target checkout, the server build is:

   ```sh
   cd api
   go build -o <new-binary-path> ./cmd/server
   ```

2. Upgrade the renderer inputs to the same target ref. In live mode, the host runs the Astro renderer beside the binary. In static mode, [Hosting](../../docs/guides/hosting.md#static-mode) requires the `web/` checkout, its installed dependencies and the build tool to be visible to the API process.
3. Apply the planned environment changes in the service definition or environment file.
4. Stop every old API process and any live-mode renderer process, install the target artifacts, start the API with its usual manager, start the renderer in live mode, and read the API log. If several API replicas share the database, stop all of them before starting the target; none may continue writing with the old binary.

## Verify after startup

Use the public origin for front-door checks. The admin API stays private: use the SSH forwarding step from the Docker or Railway guide. Keep the admin token in the `SILL_TOKEN` environment variable or another secret store; never paste the token itself into a command, shell history or log. The same applies to the database connection URL the Railway PostgreSQL tunnel prints: it contains the password.

Run these checks:

```sh
curl -fsS https://cms.example.com/readyz
curl -fsS -H "Authorization: Bearer $SILL_TOKEN" http://localhost:8795/api/v1/admin/health
curl -sS -o /dev/null -w '%{http_code}\n' 'https://cms.example.com/<published-page-path>'
```

Replace `cms.example.com` with the install's origin and `<published-page-path>` with the exact path, without a leading slash, of a page that was published before the upgrade.

| Check | Passes when | When it fails |
| --- | --- | --- |
| `/readyz` | It answers `{"status":"ready"}` | A `503` means the running server cannot ping PostgreSQL; a connection failure can mean migration or startup failed before the listeners opened. Read the API logs for the cause. |
| Admin health | `database`, `cache`, `jobs` and `sitemap` all report `ok` | Treat `warning` or `problem` as unfinished. Database and cache problems point at infrastructure; job problems need the job and deploy logs; a static sitemap warning means content is still waiting for a successful deploy. |
| Published page | It returns the expected page, normally `200` | A `502` points at the proxy, front door or renderer path. A `404` for a page that existed before the upgrade means the route, content or static output needs investigation before editors continue. |

When the effective render mode is static, also run one deploy and verify it. Read `effective_render_mode` with `GET /api/v1/admin/settings`; when it is `static`, trigger and inspect the run with an administrator token:

```sh
curl -fsS -X POST -H "Authorization: Bearer $SILL_TOKEN" http://localhost:8795/api/v1/admin/deploys
curl -fsS -H "Authorization: Bearer $SILL_TOKEN" 'http://localhost:8795/api/v1/admin/deploys?limit=5'
```

The POST returns `202` and queues a full deploy, or joins the full deploy already queued or running. Wait for that run, normally a new `republish` row or the existing `publish` row that absorbed it, to finish. It passes only when its `status` is `succeeded`. A failed run reports `failure_reason` and may report `failed_page`; the previous `STATIC_OUTPUT_DIR/current` build stays in place. Read the API log for the build error, fix the build input or configuration, and run the deploy again. Never copy files into `STATIC_OUTPUT_DIR/current` by hand to make the check pass.

## Roll back only by restoring

When the upgrade cannot be fixed forward:

1. Stop every target API process so the database no longer changes.
2. Restore the pre-upgrade database dump and the matching media backup with [Backups](../../docs/guides/backups.md). Prefer an empty database created with the database owner's normal tools, then point the deployment at it. The admin API's live restore refuses a backup whose applied migrations differ from the site's, so it is not the rollback path after the target has migrated.
3. Deploy or start the previous build only after the restore is complete and the configuration points at the restored database and media.
4. Repeat the readiness, admin-health, published-page and, in static mode, deploy checks. Report the backup timestamp clearly: writes after it are not in the restored site.

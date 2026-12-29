# Deploy to Railway

Run the CMS on Railway in live mode with three resources: PostgreSQL, the Go API/front door, and the Astro renderer. Only the front door gets a public domain.

Sill is in early access; check the [changelog](../../CHANGELOG.md) before you upgrade. This guide deploys the running system; it does not make the admin API public. The admin listener stays on Railway's private network.

## What runs

| Service | Runs | Network |
| --- | --- | --- |
| PostgreSQL | Content, users, sessions, redirect rules and River job tables | Private |
| `api` | One Go binary from `api/Dockerfile`: migrations at startup, River jobs, the admin API and internal public content API on `8795`, media, and the public front door on `8080` | Public only on `8080` |
| `web` | The Astro server-mode renderer from `web/Dockerfile` on `4321` | Private |

A publish queues a River job in PostgreSQL. The job purges cache tags over PostgreSQL LISTEN/NOTIFY, so Railway does not need a build hook, Redis or a CDN purge for normal publishing. Several API replicas can share the same database because every replica hears the purge notification. Rate limits and the key that exempts the site's own searches are kept per replica, so one replica is the supported shape for search; see [Rate limits](../reference/api.md#rate-limits).

Live mode is the mode this guide deploys. `SITE_RENDER_MODE=static` needs the Astro checkout, its dependencies and Bun inside the API process; the included API image does not contain them. The static mode requirements are in [Hosting](hosting.md#static-mode).

## Before you begin

You need:

- a Railway project and access to this repository,
- a public hostname for the site, such as `https://cms.example.com`,
- a long random value for the session encryption key.

Generate it locally:

```sh
openssl rand -hex 32
```

[Configuration](../reference/configuration.md) is the complete environment variable reference. This guide names the variables a Railway deployment must set; use the reference for optional cache, logging, webhook, AI-policy and media settings.

## Create the services

1. In the Railway project, add a PostgreSQL database. The examples below assume its service name is `Postgres`; if you choose another name, use that exact, case-sensitive name in the variable reference.
2. Add a service named `api` from this repository. Set its root directory to `/api`. Railway detects and builds the `Dockerfile` there. The image's entrypoint is already correct; do not add a start command.
3. Add a second service named `web` from the same repository. Set its root directory to `/web`. Railway detects and builds the `Dockerfile` there.
4. Do not add a public domain to PostgreSQL or `web`; they are reachable only inside the project.

Railway's private DNS uses the service name. If you rename `api` or `web`, change the internal URLs below to the new names.

## Set the API service variables

Set these variables on the `api` service:

| Variable | Value |
| --- | --- |
| `DATABASE_URL` | `${{Postgres.DATABASE_URL}}` |
| `APP_ENV` | `production` |
| `SESSION_ENCRYPTION_KEY` | the random value generated above |
| `SITE_URL` | the site's final public origin, for example `https://cms.example.com` |
| `ADMIN_URL` | the admin app's public origin, for example `https://admin.example.com` |
| `RENDER_ORIGIN_URL` | `http://web.railway.internal:4321` |
| `PORT` | `8080` |

Upgrade note: set `SESSION_ENCRYPTION_KEY` before deploying this version, or the server will not start.

`DATABASE_URL` is a reference to the database service's private connection variable. Do not use the database's public TCP proxy for the API. `PORT` is not a CMS setting; the Go server still listens on `SITE_LISTEN_ADDR`. Railway uses `PORT` to choose the port its deployment health check probes, so set it to the front-door port `8080`. Set `ADMIN_URL` also when `MAIL_DRIVER` is empty: invite and password links point there, including links copied from the admin.

The API uses the defaults `LISTEN_ADDR=:8795`, `SITE_LISTEN_ADDR=:8080`, `PAGE_CACHE=memory` and `PUBLISHERS=cache`. Leave `TRUSTED_PROXIES` empty unless you know stable CIDRs for a proxy you put in front of Railway; the variable accepts CIDRs only and controls which `X-Forwarded-For` hops are trusted for rate limiting. Railway's edge proxies every public request, so untokened public API clients can share the same `PUBLIC_API_RATE` bucket when `TRUSTED_PROXIES` is empty; raise `PUBLIC_API_RATE` when the untokened public API is used, or set it to `0` when it is not. Site search does not share the API's `PUBLIC_SEARCH_RATE` bucket: the front door and the API run in one service and share a key in memory, the renderer passes that key on, and the API skips its per-client search limit for requests that carry it. The front door's own per-visitor search limit still keys on the address it sees, which is Railway's edge while `TRUSTED_PROXIES` is empty. So do the limits of the visitor comment form: all visitors then share 30 form requests in 15 minutes. Never add the renderer service or Railway's private network to `TRUSTED_PROXIES`.

For media, use S3-compatible storage for persistent uploads. The container filesystem is ephemeral, and the included image runs as the non-root `cms` user while Railway mounts volumes as root, so a Railway volume at `/data/media` is not writable unless the whole service is run as root. Create a Railway bucket or use another S3-compatible service and set `MEDIA_DRIVER=s3` with the `MEDIA_S3_*` variables from [Media storage](media-storage.md#s3-compatible-storage). Map the bucket credential fields to `MEDIA_S3_ENDPOINT`, `MEDIA_S3_REGION`, `MEDIA_S3_BUCKET`, `MEDIA_S3_ACCESS_KEY_ID` and `MEDIA_S3_SECRET_ACCESS_KEY`. Railway buckets use virtual-hosted-style URLs for new buckets, which corresponds to `MEDIA_S3_PATH_STYLE=false`; use the URL style shown in the bucket's credentials.

When the bucket or CDN has a public media origin, set the same `MEDIA_PUBLIC_URL` (and `MEDIA_S3_PREFIX`, when used) on `api` and `web`. Railway buckets are private, so leave `MEDIA_PUBLIC_URL` unset for them; the front door streams media through the API's credentials.

## Set the renderer service variables

Set these variables on the `web` service before its first build:

| Variable | Value |
| --- | --- |
| `CMS_API_URL` | `http://api.railway.internal:8795` |
| `PORT` | `4321` |
| `CMS_MEDIA_URL` | `http://api.railway.internal:8080` |
| `SITE_URL` | the same public origin as on `api` |
| `MEDIA_PUBLIC_URL` | the same public media origin as on `api`, or leave it unset |
| `MEDIA_S3_PREFIX` | the same key prefix as on `api` when `MEDIA_PUBLIC_URL` is set, or leave it unset |

Set `PORT=4321` explicitly so Railway and the Astro server agree on the renderer port. Without it, Railway's injected value can differ from the image default while the API service's `RENDER_ORIGIN_URL` expects `4321`. `SITE_URL`, `CMS_MEDIA_URL`, `MEDIA_PUBLIC_URL` and `MEDIA_S3_PREFIX` are declared as `ARG` in `web/Dockerfile`, so Railway passes same-named service variables into the Docker build and bakes the values into the renderer image. Changing one of them needs a web service redeploy, not only a restart. `CMS_API_URL` and the runtime `SITE_*` settings are read when the renderer runs.

Set optional public identity variables such as `SITE_DESCRIPTION` and `SITE_THEME` on `web`. A theme chosen in [Settings → Theme](themes.md) wins over `SITE_THEME`. Set `SITE_NAME` on both `api` and `web`, as for `SITE_NOINDEX` below: the API's site check reads it to count SEO title lengths as served. Set the `SITE_AI_*` values on both services too: the same values keep the admin's defaults and the public pages in agreement. When you use `SITE_NOINDEX`, set it on both `api` and `web` and restart both after changing it: the API's front door reads it for `/robots.txt`, and the renderer reads it for pages and generated files. Their meanings and defaults are in [Configuration](../reference/configuration.md).

## Deploy and expose the front door

1. Deploy both services. The API applies the CMS and River migrations when its process starts, before it opens its listeners.
2. On the `api` service, set the health check path to `/readyz` and allow enough time for the first migration run. `/readyz` answers `503` until PostgreSQL is reachable; it never includes the database error in the response.
3. Add the public Railway or custom domain only to `api`, targeted at port `8080`. Use the same origin, including `https://` and no path, as `SITE_URL`.
4. Keep port `8795` private. It carries admin API routes and the internal content API used by the renderer. Keep `web` private; it is an internal render origin.

Verify readiness and the public front door, replacing the origin with yours:

```sh
curl -fsS https://cms.example.com/readyz
curl -sS -o /dev/null -w '%{http_code}\n' https://cms.example.com/
```

The readiness endpoint returns `{"status":"ready"}` when the database is reachable. The second command prints a status. A CMS-generated `404` is expected before any home entry exists and still proves the front door and renderer are connected; a `502` is a deployment problem.

TLS for the public domain ends at Railway's edge, so Railway's TLS stack, not the CMS, decides whether visitor and editor traffic gets a quantum-safe key exchange. If you put your own proxy in front of Railway, use one whose TLS stack offers the hybrid `X25519MLKEM768` key exchange, for example a current Caddy, or nginx or HAProxy built on OpenSSL 3.5 or later. The hop from that proxy to Railway still depends on Railway's edge. The CMS serves plain HTTP behind the edge, and its own outbound TLS connections offer `X25519MLKEM768` by default. Keep that default: do not pin `CurvePreferences` in code or set `GODEBUG=tlsmlkem=0`, either of which turns it off.

## Create the first administrator

The operations CLI is not included in the server image. Create the first user from a checkout of this repository on a machine with Go 1.26, using a database connection reachable from that machine. Install and authenticate the Railway CLI, link the checkout to the project with `railway link --project <project-id-or-name>`, and open a private PostgreSQL tunnel without making the database public:

```sh
railway connect Postgres --tunnel-only
```

Leave that tunnel open, copy the connection URL it prints, and in a second terminal run:

```sh
cd api
DATABASE_URL='<printed-connection-url>' go run ./cmd/sill user create \
  --email you@example.com --name "You" --role administrator
```

The command prints a `cms_...` API token once. Store it as a secret. It authenticates to the admin API listener, which remains private in this deployment.

## Access the admin API

Reach the private admin listener through Railway SSH rather than a public domain. The first Railway SSH connection prompts you to register a local SSH key. Copy the API service instance ID from the service's command palette, then hold a local forward open:

```sh
SERVICE_INSTANCE_ID=paste-the-service-instance-id-here
ssh -N -L 8795:127.0.0.1:8795 "${SERVICE_INSTANCE_ID}@ssh.railway.com"
```

While that command runs, the admin API is `http://localhost:8795` on your machine. Use the `cms_...` token as described in the [API reference](../reference/api.md).

## Backups

Back up both the PostgreSQL database and the uploaded media. Media in the default container filesystem are ephemeral; S3-compatible media are in the configured bucket. Use [Backups](backups.md) for the procedure: `scripts/backup.sh` writes a compressed PostgreSQL dump, and `scripts/restore.sh` restores it after checking the target database.

## Troubleshooting

### The API service exits during startup

Read the API deploy logs first. Startup fails when `DATABASE_URL` is missing or when migrations cannot finish. Configuration errors are logged without secrets.

### `/readyz` returns 503

The process is running but cannot ping PostgreSQL. Check that `DATABASE_URL` references the PostgreSQL service in the same Railway project and environment. The readiness response deliberately omits the database error; use the service logs for the cause.

### The deployment health check reports service unavailable

Railway probes the port in its `PORT` variable. Set `PORT=8080` on the `api` service so the probe reaches the front door; the variable does not change the CMS listen addresses.

### The public domain returns 502

Check the two private URLs first: the API service must use `RENDER_ORIGIN_URL=http://web.railway.internal:4321`, and the renderer must use `CMS_API_URL=http://api.railway.internal:8795`. Both use `http`, not `https`, inside Railway's private network. Confirm that `PORT=4321` is set on `web`. In an older IPv6-only Railway environment, also set `HOST=::` on `web`; the image default `HOST=0.0.0.0` is IPv4-only. Finally, check that the public domain targets port `8080` on `api`, not `8795` or `4321`.

### Pages render without current content or media

Broken resized images can mean `CMS_MEDIA_URL` was unset or wrong when the web image was built; set it to the API front door's private address and redeploy `web`.

### Uploaded media disappear after a deploy

The container filesystem is ephemeral. Configure S3-compatible media storage for persistent uploads. A Railway volume is root-owned and does not work with the image's non-root user unless the service runs as root, and volumes cannot be shared by replicas.

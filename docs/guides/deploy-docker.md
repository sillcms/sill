# Deploy to a plain Docker host

Run the whole CMS on one Docker host with the compose `app` profile: PostgreSQL, the Go API/front door and the Astro renderer. Put a TLS reverse proxy in front of the front door and keep every other port private.

Sill is in early access; check the [changelog](../../CHANGELOG.md) before you upgrade. The admin API listener is private by design; this guide does not expose it on the internet. For one small server with PostgreSQL, the admin and static builds in a single container, use [One container](one-container.md) instead.

## What runs

| Container | Runs | Ports and storage |
| --- | --- | --- |
| `postgres` | PostgreSQL 17 for content, users, redirects and River jobs | `127.0.0.1:5442` on the host; persistent `pgdata` volume |
| `api` | One Go binary: migrations at startup, River jobs, the admin API and internal public content API on `8795`, media and the public front door on `8080` | `8795` bound to `127.0.0.1`; `8080` published by Docker; persistent `media` volume for local media |
| `web` | Astro server-mode renderer | `4321` bound to `127.0.0.1` |

A content write queues a River job in the same PostgreSQL transaction. After the debounce, the job purges the affected cache tags through PostgreSQL LISTEN/NOTIFY; the public site does not rebuild. The renderer and admin API are not public services.

The compose stack runs live mode. `SITE_RENDER_MODE=static` is a CMS feature, but the compose file does not pass the static-mode settings to `api`, and the included API image does not contain the `web/` checkout, its dependencies or Bun, which the static publisher needs. To use static mode, build a custom image or host layout that meets the requirements in [Hosting](hosting.md#static-mode).

## Prerequisites

- Docker with the compose plugin on the host.
- A checkout of this repository on the host.
- DNS for the public hostname pointing at the host.
- A TLS reverse proxy on the host or in front of it. The examples use `cms.example.com`; replace it with your hostname.
- Go 1.26 on the host, needed once to create the first administrator because the server image contains only the server binary.

## Configure the environment

Copy the example file and edit `.env`:

```sh
cp .env.example .env
```

Generate `POSTGRES_PASSWORD` and `SESSION_ENCRYPTION_KEY` by running this command once for each value:

```sh
openssl rand -hex 32
```

Set at least:

```dotenv title=".env"
POSTGRES_PASSWORD=<one-random-hex-value>
SESSION_ENCRYPTION_KEY=<another-random-hex-value>
APP_ENV=production
SITE_URL=https://cms.example.com
ADMIN_URL=https://admin.example.com
```

Upgrade note: set `SESSION_ENCRYPTION_KEY` before deploying this version, or the server will not start.

`ADMIN_URL` is the public origin where you serve the admin app. Set it also without email: invite and password links point there, including links copied from the admin. Replace `admin.example.com` with that origin.

The defaults run live mode with `PAGE_CACHE=memory`, `PUBLISHERS=cache`, local media under `/data/media` in the `api` container, and a ten MiB upload limit. Optional cache lifetime, public API rate, media, logging, webhook and site identity settings are documented in [Configuration](../reference/configuration.md).

## Start the stack

From the repository root:

```sh
docker compose --profile app up -d --build
docker compose ps
```

Compose starts PostgreSQL first and waits for its health check before starting `api`. When the API process starts it applies the CMS and River migrations automatically; there is no separate migration command. The `api` container's own health check probes `http://127.0.0.1:8795/healthz`, which proves the process is answering but does not touch the database.

Inspect startup failures with:

```sh
docker compose logs api
docker compose logs web
```

The API stops within 9 seconds of `docker compose stop` or a new `up`, also when PostgreSQL does not answer. Running requests and jobs get 6 of them. That fits Docker's default wait of 10 seconds, so the service sets no `stop_grace_period`; a shorter one can cut off running requests and lose the last minute of page cache counts.

## Put TLS in front

Expose only the front door through the reverse proxy. When Caddy runs directly on the Docker host, a minimal virtual host is:

```caddyfile title="Caddyfile"
cms.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

Keep the original `Host` header and the proxy's `X-Forwarded-For` header. Pass `POST` requests and their bodies for `/_comments/` through unchanged, and do not cache their answers: they are the visitor comment form and already carry `Cache-Control: no-store`. The proxy may append the address of the peer that connected to it to the header it received, or send that address as a further `X-Forwarded-For` line; Sill reads all lines in order. Then set `TRUSTED_PROXIES` in `.env` to the proxy's stable client address as a CIDR. When Caddy runs on the same Docker host and proxies to `127.0.0.1:8080`, the container sees the compose network gateway, for example `172.18.0.1`, not the host's public address. After starting the stack, print that gateway with:

```sh
docker inspect "$(docker compose --profile app ps -q api)" --format '{{range .NetworkSettings.Networks}}{{printf "%s\n" .Gateway}}{{end}}'
```

Set the printed address as a `/32` in `.env`:

```dotenv title=".env"
TRUSTED_PROXIES=172.18.0.1/32
```

Replace `172.18.0.1/32` with the gateway or proxy address the CMS container actually sees. Do not trust a broad network only to make rate limiting work. When the variable is empty, `X-Forwarded-For` is ignored and clients behind one proxy share the proxy address for public API rate limiting.

Leave the front door and the `web` renderer out of `TRUSTED_PROXIES`. The API recognises the site's own search requests by a key the front door shares with it in memory, and the front door limits them per visitor, so visitors do not share the API's `PUBLIC_SEARCH_RATE` bucket. This needs one API service: a second replica behind `CMS_API_URL` does not know the key, see [Rate limits](../reference/api.md#rate-limits). With no proxy in front, as in the default compose setup, the front door sees each visitor's own address.

Compose publishes `8080` on the host's interfaces so the reverse proxy can reach it. Docker-published ports bypass ufw and firewalld `INPUT` rules because Docker uses its own iptables chains. When the proxy runs on the same host, bind the front door to loopback in `compose.override.yaml` instead of relying on those firewall rules:

```yaml title="compose.override.yaml"
services:
  api:
    ports: !override
      - "127.0.0.1:8795:8795"
      - "127.0.0.1:8080:8080"
```

The `8795` mapping is repeated because `!override` replaces the service's whole port list. Compose reads `compose.override.yaml` automatically. Recreate the containers with `docker compose --profile app up -d` after adding the file. Compose already binds `8795`, `4321` and `5442` to loopback. Do not expose PostgreSQL or the renderer publicly.

TLS ends at your reverse proxy, so the proxy decides whether visitor and editor traffic gets a quantum-safe key exchange. Use a proxy whose TLS stack offers the hybrid `X25519MLKEM768` key exchange, for example a current Caddy, or nginx or HAProxy built on OpenSSL 3.5 or later. The CMS serves plain HTTP behind the proxy, and its own outbound TLS connections offer `X25519MLKEM768` by default. Keep that default: do not pin `CurvePreferences` in code or set `GODEBUG=tlsmlkem=0`, either of which turns it off.

## Check readiness

After the proxy is configured, check the front door's readiness endpoint:

```sh
curl -fsS https://cms.example.com/readyz
curl -sS -o /dev/null -w '%{http_code}\n' https://cms.example.com/
```

`/readyz` returns `{"status":"ready"}` only when the server can ping PostgreSQL; it sends `Cache-Control: no-store` and is never cached. Use `/readyz` for load-balancer or external monitoring checks. Use `/healthz` on the API listener only as a process liveness check, because it does not test the database.

The second command prints a status. A CMS-generated `404` is expected before content exists and still proves the front door reached the renderer; a `502` means the proxy, front door or renderer path is broken.

## Create the first administrator

The `api` image does not include the `sill` operations CLI. Run it from the repository checkout on the host, where compose exposes PostgreSQL on `127.0.0.1:5442`:

```sh
POSTGRES_PASSWORD=$(sed -n 's/^POSTGRES_PASSWORD=//p' .env | tail -n 1)
cd api
DATABASE_URL="postgres://cms:${POSTGRES_PASSWORD}@127.0.0.1:5442/cms?sslmode=disable" \
  go run ./cmd/sill user create --email you@example.com --name "You" --role administrator
```

The command prints a `cms_...` API token once. Store it as a secret; only its hash is stored. The token authenticates to the admin API on the private `8795` listener.

## Access the admin API

The compose file binds the admin API to the Docker host's loopback interface. When you work from another machine, forward it over SSH instead of publishing it:

```sh
ssh -N -L 8795:127.0.0.1:8795 deploy@cms.example.com
```

Replace `deploy@cms.example.com` with the user and host you use for SSH administration. While that command runs, the admin API is `http://localhost:8795` on your machine. Use the `cms_...` token as described in the [API reference](../reference/api.md).

## Backups and media

Back up PostgreSQL and uploaded media together. With the default local driver, media are files in the compose `media` volume mounted at `/data/media` in the `api` container. With `MEDIA_DRIVER=s3`, media are in the configured bucket instead; see [Media storage](media-storage.md).

Use [Backups](backups.md) for the procedure: `scripts/backup.sh` writes a compressed PostgreSQL dump, and `scripts/restore.sh` restores it after checking the target database. Do not treat the static-site output as backup; it can be rebuilt from the database and media.

## Troubleshooting

### Compose refuses to start

`POSTGRES_PASSWORD` is required because it is interpolated into the API's `DATABASE_URL`. Set it in `.env`. Changing it later does not change the password inside an existing PostgreSQL volume; use the original password or change the database password deliberately.

### The API keeps restarting

Read `docker compose logs api`. Startup fails when `DATABASE_URL` is wrong or when a migration fails. The renderer does not start serving correct pages until the API is healthy.

### `/readyz` returns 503

The front-door process is running but cannot ping PostgreSQL. Check the database container and the password in the API's constructed `DATABASE_URL`. The readiness response omits the database error by design; use the API logs for the cause.

### The site returns 502 through the proxy

Confirm the proxy targets `127.0.0.1:8080` or the host's front-door port, not `8795` or `4321`. Then check `docker compose logs web`: the renderer must reach `http://api:8795` inside the compose network.

### Media uploads disappear after recreating containers

The media directory must be on the named `media` volume. If you changed `MEDIA_DIR`, mount persistent storage at that path. For object storage, configure `MEDIA_DRIVER=s3` and the settings in [Media storage](media-storage.md#s3-compatible-storage).

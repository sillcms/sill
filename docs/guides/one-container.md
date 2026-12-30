# One container

`Dockerfile.one` builds a single container for a small Sill site. It contains PostgreSQL 17, the Go server and operations CLI, the Astro renderer and its build dependencies, and the built admin. One volume at `/data` holds the database, uploaded media, static builds, backups, exports and secrets.

Use this layout for one server and a small site. Everything shares the container's CPU and memory, PostgreSQL cannot be replicated or upgraded separately, and a second container cannot safely use the same volume. Larger sites, more than one API process and managed databases belong on the multi-service layout in [Deploy to a plain Docker host](deploy-docker.md). A custom theme is not an installation setting: build the image from a checkout that contains the theme, because nothing downloads when the container starts.

## Build and install

Build the image from the repository root:

```sh
docker build -f Dockerfile.one -t sill-one:local .
```

Create one volume and one settings file. `SITE_URL` is the public site origin and `ADMIN_URL` the public admin origin; both are required. The file can hold secrets, so keep it at mode `0600`; use the same file for installation and later upgrades.

`TRUSTED_PROXIES` must name the address the container sees for the TLS proxy. For a proxy on the Docker host and the default bridge network, that address is the bridge gateway. Read it before writing the file:

```sh
docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}'
```

Create the settings file with that address as a single-address range:

```sh
mkdir -p sill-one
chmod 0700 sill-one
cat > sill-one/sill.env <<EOF
SITE_URL=https://www.example.com
ADMIN_URL=https://admin.example.com
TRUSTED_PROXIES=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')/32
EOF
chmod 0600 sill-one/sill.env
```

Start the container with the settings file:

```sh
docker volume create sill-data
docker run -d --name sill \
  -p 127.0.0.1:8080:8080 \
  -p 127.0.0.1:8090:8090 \
  --env-file sill-one/sill.env \
  -v sill-data:/data \
  sill-one:local
```

On the first start the container initializes PostgreSQL with access only on its private Unix socket, builds the renderer with the runtime `SITE_URL`, applies migrations and starts the parts in order. PostgreSQL, the internal API and the renderer listen only inside the container. Docker publishes the site on host port `8080` and the admin on `8090`; the example binds both to loopback so only the host's TLS proxy can reach them. Read startup failures with `docker logs sill`.

Put TLS in front of both names. Send the site hostname to `127.0.0.1:8080` and the admin hostname to `127.0.0.1:8090`, preserving `Host` and setting `X-Forwarded-Proto` to the visitor-facing scheme. A minimal Caddy configuration is:

```caddyfile title="Caddyfile"
www.example.com {
	reverse_proxy 127.0.0.1:8080
}

admin.example.com {
	reverse_proxy 127.0.0.1:8090
}
```

The admin listener serves the admin files and forwards to the internal API only what the admin calls: `/api/v1/admin` and below, and `GET /api/public/v1/settings`. It answers `404` to every other `/api` path, and to any path with a `.` or `..` segment, an encoded slash or a control character. Uploaded files under `/media/` can be read there too, with `GET` and `HEAD`: the listener asks the site for them, so a file the site does not serve is not served on the admin port either. The public API is on the site's port. Do not proxy the admin API as a separate public service.

`TRUSTED_PROXIES` controls which proxy may supply `X-Forwarded-For` and `X-Forwarded-Proto`. Sign-in, invite, search and comment limits use the visitor address those headers carry, so the setting must be right for the TLS proxy. List only the outside proxy in `sill.env`; the container adds its own admin listener at `127.0.0.1/32` where the internal API needs it. The example's `/32` trusts exactly one IPv4 address; use `/128` for one IPv6 address. Do not use `0.0.0.0/0`, the whole Docker network or another wide range: every peer in that range could choose visitor addresses, evade its own limits or make other visitors share one limit. If the proxy runs somewhere other than the Docker host, inspect the network the container uses and trust only the proxy address the container sees.

## Create the first administrator

Create the user inside the container:

```sh
docker exec -it sill sill user create --email you@example.com --name "You" --role administrator
```

The command prints a `cms_...` API token once; only its hash is stored. For browser sign-in, print a one-time password-reset link:

```sh
docker exec -it sill sill user reset-link you@example.com
```

Open the link, choose a password and sign in at `ADMIN_URL`. Setting a password through a reset link revokes every API token of the account, the one printed above included. If you use the API, create a token under **API tokens** in the admin after you have signed in, and store it as a secret.

## Settings and secrets

The image defaults to `APP_ENV=production`, `PUBLISHERS=cache,static` and live rendering. Live mode is the initial mode; an administrator can switch the site to static mode in the admin, after which a publish builds the same Astro site as files under `/data/site`.

Optional settings from [Configuration](../reference/configuration.md) belong in the same `sill.env` file, one `NAME=value` per line. Secret values can also be files in `/data/secrets`: the file name is the environment variable, for example `/data/secrets/SMTP_PASSWORD` or `/data/secrets/MEDIA_S3_SECRET_ACCESS_KEY`. An environment variable wins over its file. The container keeps the directory at mode `0700` and a recognized secret file at `0600`; secret values are never built into the image or written to the log.

When `SESSION_ENCRYPTION_KEY` is neither in the environment nor in `/data/secrets/SESSION_ENCRYPTION_KEY`, the container generates one inside `/data/secrets` and reuses it on later starts. Keep that file with the database backup when moving the volume; losing it ends sessions and makes values encrypted with it unreadable. When the database exists and that file is missing or empty, and the environment gives no key, the container stops and says so instead of making a new key: put the old key back. A key given in the environment is not copied into `/data`: it must be given again every time the container is recreated, which the retained `sill.env` file does. When the environment and `/data/secrets` hold different keys, the environment key wins and startup logs one line saying so without either value.

## Publish to Cloudflare Pages

The image carries the pinned `wrangler` upload tool, so a one-container site can use the `pages` publisher. Follow [Publish a static site to Cloudflare Pages](publish-to-cloudflare-pages.md) for the Cloudflare token, project, branch and limits. In this layout put `PUBLISHERS=cache,static,pages`, `CLOUDFLARE_ACCOUNT_ID`, `CLOUDFLARE_PAGES_PROJECT` and `CLOUDFLARE_PAGES_BRANCH` in `sill.env`; `SITE_URL` there is the project address or custom domain. Put the token in `/data/secrets/CLOUDFLARE_API_TOKEN`; an environment value in `sill.env` also works and wins over the file. Set `SITE_RENDER_MODE=static` in `sill.env` or choose static mode in the admin, and recreate the container after changing its environment file.

## Upgrade

Back up first, then build the new image from the new checkout and recreate the container on the same volume:

```sh
docker build -f Dockerfile.one -t sill-one:local .
docker stop sill
docker rm sill
docker run -d --name sill \
  -p 127.0.0.1:8080:8080 \
  -p 127.0.0.1:8090:8090 \
  --env-file sill-one/sill.env \
  -v sill-data:/data \
  sill-one:local
```

Startup applies new database migrations. Static output and the runtime renderer are rebuilt; content, users, media and backups stay in `/data`.

The container refuses a database written by another PostgreSQL major version. To cross such an upgrade, take a database backup with the old image and follow [Move to a new volume](#move-to-a-new-volume) with the new image. Never let the new server open the old PostgreSQL data directory.

## Backup and restore

Use the admin backup screen or API for the database. The image includes the matching PostgreSQL client tools, and backup files are written under `/data/backups`, which is not served publicly. Download copies off the server. Back up uploaded media under `/data/media` at the same point in time; the database dump does not contain their bytes. Do not treat `/data/site` as a backup: static files can be built again.

A restore into the same database follows [Backups](backups.md). A stopped-container copy of the whole `/data` volume is also a consistent backup, but a copy taken while PostgreSQL is running is not. A copy of `/data` holds the database, its backups and the keys in `/data/secrets` that open its sealed values: guard it like a password.

### Move to a new volume

The dump must come after every write has stopped: scheduled jobs write as well as editors, so closing the admin is not enough. Stop the old container first, then open its database only with PostgreSQL in the image that last ran this volume; a new image can carry another PostgreSQL major version. The dump goes straight onto the new volume, readable only by the image's user. It is a full copy of the database, password hashes included, so the restore block deletes it once the restore has succeeded. `pg_dump -Fc` writes the custom format `scripts/backup.sh` writes, and `scripts/restore.sh` accepts it. In these commands `sill-one:local` is the image the replacement will run. Each block runs in a separate `sh -eu`; the first failed command ends that block without ending your shell, and removes the block's temporary container, so nothing keeps the old database open. After a failure in the first block, `docker start sill` brings the old site back; remove `sill-data-new` before you try again.

```sh
sh -eu <<'EOF'
docker stop sill
old_image=$(docker inspect sill --format '{{.Image}}')
docker volume create sill-data-new
docker run -d --name sill-move-db --network none \
  -v sill-data:/old \
  -v sill-data-new:/data \
  --entrypoint /bin/sh "$old_image" -c '
    mkdir -p /tmp/postgres-run &&
    chmod 700 /tmp/postgres-run &&
    exec /usr/lib/postgresql/$PG_MAJOR/bin/postgres -D /old/postgres -k /tmp/postgres-run -c listen_addresses= -c unix_socket_permissions=0700
  '
trap 'docker rm -f sill-move-db >/dev/null 2>&1 || true' EXIT
ready=no
for i in $(seq 1 30); do
  if docker exec sill-move-db pg_isready -h /tmp/postgres-run -U cms -d postgres >/dev/null 2>&1; then
    ready=yes
    break
  fi
  sleep 1
done
test "$ready" = yes
docker exec sill-move-db sh -c 'umask 077 && exec pg_dump -Fc --compress=6 \
  --exclude-table=trash_restore_marker \
  -h /tmp/postgres-run -U cms -d cms -f /data/move.dump'
docker stop sill-move-db
EOF
```

Copy the original secrets before the replacement container's first start: that start would otherwise generate a different `SESSION_ENCRYPTION_KEY`, and copying the file later would not change the key the already running API read at startup. Mount the new volume at `/data` in the copy container: that keeps the volume owned by the image's `cms` user.

```sh
sh -eu <<'EOF'
docker run --rm --name sill-copy --network none \
  -v sill-data:/old:ro \
  -v sill-data-new:/data \
  --entrypoint /bin/sh sill-one:local -c '
    mkdir -p /data/secrets /data/media &&
    cp -a /old/secrets/. /data/secrets/ &&
    cp -a /old/media/. /data/media/
  '
EOF
```

Start a temporary container that runs only PostgreSQL on the new volume. Run the block from the checkout that built the replacement image, so `scripts/restore.sh` and its SQL files are available at `/src`. The move uses `--keep-tokens` because the stopped container cannot revoke anything after the dump; API tokens, app grants, invitations and share links keep working, while every browser session still ends. Without that flag the script revokes those tokens, grants, invitations and links. Because the restore and the replacement start are in one block, the replacement starts only after a successful restore.

```sh
sh -eu <<'EOF'
docker run -d --name sill-restore-db --network none \
  -v sill-data-new:/data \
  -v "$PWD:/src:ro" \
  --entrypoint /bin/sh sill-one:local -c '
    if [ ! -f /data/postgres/PG_VERSION ]; then
      mkdir -p /data/postgres /data/postgres-run &&
      chmod 700 /data/postgres /data/postgres-run &&
      /usr/lib/postgresql/$PG_MAJOR/bin/initdb -D /data/postgres --username=cms --auth-local=trust --auth-host=scram-sha-256
    fi &&
    exec /usr/lib/postgresql/$PG_MAJOR/bin/postgres -D /data/postgres -k /data/postgres-run -c listen_addresses= -c unix_socket_permissions=0700
  '
trap 'docker rm -f sill-restore-db >/dev/null 2>&1 || true' EXIT
ready=no
for i in $(seq 1 30); do
  if docker exec sill-restore-db pg_isready -h /data/postgres-run -U cms -d postgres >/dev/null 2>&1; then
    ready=yes
    break
  fi
  sleep 1
done
test "$ready" = yes
docker exec sill-restore-db createdb -h /data/postgres-run -U cms cms
docker exec sill-restore-db \
  env RESTORE_DATABASE_URL='postgres://cms@%2Fdata%2Fpostgres-run/cms?sslmode=disable' \
  /src/scripts/restore.sh --keep-tokens /data/move.dump
docker exec sill-restore-db rm /data/move.dump
docker stop sill-restore-db
docker run -d --name sill-new \
  -p 127.0.0.1:8080:8080 \
  -p 127.0.0.1:8090:8090 \
  --env-file sill-one/sill.env \
  -v sill-data-new:/data \
  sill-one:local
EOF
```

The socket address in `RESTORE_DATABASE_URL` is percent-encoded because PostgreSQL URLs carry the Unix socket directory in their host part. The replacement's first start finds the restored database and the original secrets together, so values sealed with the old volume's generated `SESSION_ENCRYPTION_KEY`, such as webhook signing secrets, remain readable. Keep the stopped `sill` container and old volume until the replacement is checked. If a publishing host is connected in the admin, turn publishing on again under **Publishing**: a restore switches it off. To go back, stop and remove `sill-new`, then `docker start sill`.

## Operating limits

- One container and one server only; do not run a second container on the volume.
- Small sites: rendering, PostgreSQL, background jobs and static builds share one allocation. Give the container at least the combined memory guidance in [Server requirements](server-requirements.md), and measure the site before reducing it.
- Static builds need temporary disk space in the container filesystem as well as the final output in `/data`.
- The renderer is rebuilt at every container start so canonical URLs and media settings match the runtime environment. Nothing is downloaded during that build.
- All programs in the container run as one user, so a flaw in a theme or an npm package can reach the database and the keys in `/data/secrets`.
- PostgreSQL listens only on a Unix socket inside the container. External database tools are not part of this layout.
- Plain `docker stop` gives the container Docker's ten-second shutdown grace period. The supervisor's shared shutdown deadline is eight seconds, so the stop commands in this guide fit without `--time`.

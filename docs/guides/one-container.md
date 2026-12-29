# One container

`Dockerfile.one` builds a single container for a small Sill site. It contains PostgreSQL 17, the Go server and operations CLI, the Astro renderer and its build dependencies, and the built admin. One volume at `/data` holds the database, uploaded media, static builds, backups, exports and secrets.

Use this layout for one server and a small site. Everything shares the container's CPU and memory, PostgreSQL cannot be replicated or upgraded separately, and a second container cannot safely use the same volume. Larger sites, more than one API process and managed databases belong on the multi-service layout in [Deploy to a plain Docker host](deploy-docker.md). A custom theme is not an installation setting: build the image from a checkout that contains the theme, because nothing downloads when the container starts.

## Build and install

Build the image from the repository root:

```sh
docker build -f Dockerfile.one -t sill-one:local .
```

Create one volume and start the container. `SITE_URL` is the public site origin and `ADMIN_URL` the public admin origin; both are required.

```sh
docker volume create sill-data
docker run -d --name sill \
  -p 127.0.0.1:8080:8080 \
  -p 127.0.0.1:8090:8090 \
  -e SITE_URL=https://www.example.com \
  -e ADMIN_URL=https://admin.example.com \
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

The admin listener serves the admin files and forwards same-origin `/api` requests to the internal API. Do not proxy the admin API as a separate public service.

## Create the first administrator

Create the user inside the container:

```sh
docker exec -it sill sill user create --email you@example.com --name "You" --role administrator
```

The command prints a `cms_...` API token once; only its hash is stored. For browser sign-in, print a one-time password-reset link:

```sh
docker exec -it sill sill user reset-link you@example.com
```

Open the link, choose a password and sign in at `ADMIN_URL`. Store the API token as a secret if you use the API; it is not the browser password.

## Settings and secrets

The image defaults to `APP_ENV=production`, `PUBLISHERS=cache,static` and live rendering. Live mode is the initial mode; an administrator can switch the site to static mode in the admin, after which a publish builds the same Astro site as files under `/data/site`.

Optional settings from [Configuration](../reference/configuration.md) can be passed with `-e`. Secret values can also be files in `/data/secrets`: the file name is the environment variable, for example `/data/secrets/SMTP_PASSWORD` or `/data/secrets/MEDIA_S3_SECRET_ACCESS_KEY`. An environment variable wins over its file. The container keeps the directory at mode `0700` and a recognized secret file at `0600`; secret values are never built into the image or written to the log.

When `SESSION_ENCRYPTION_KEY` is neither in the environment nor in `/data/secrets/SESSION_ENCRYPTION_KEY`, the container generates one inside `/data/secrets` and reuses it on later starts. Keep that file with the database backup when moving the volume; losing it ends sessions and changes encrypted values that depend on it.

## Upgrade

Back up first, then build the new image from the new checkout and recreate the container on the same volume:

```sh
docker build -f Dockerfile.one -t sill-one:local .
docker stop sill
docker rm sill
docker run -d --name sill \
  -p 127.0.0.1:8080:8080 \
  -p 127.0.0.1:8090:8090 \
  -e SITE_URL=https://www.example.com \
  -e ADMIN_URL=https://admin.example.com \
  -v sill-data:/data \
  sill-one:local
```

Startup applies new database migrations. Static output and the runtime renderer are rebuilt; content, users, media and backups stay in `/data`.

The container refuses a database written by another PostgreSQL major version. To cross such an upgrade, take a database backup with the old image, start the new image with an empty volume, restore the backup and restore the matching media files and secrets. Never let the new server open the old PostgreSQL data directory.

## Backup and restore

Use the admin backup screen or API for the database. The image includes the matching PostgreSQL client tools, and backup files are written under `/data/backups`, which is not served publicly. Download copies off the server. Back up uploaded media under `/data/media` at the same point in time; the database dump does not contain their bytes. Do not treat `/data/site` as a backup: static files can be built again.

A restore follows [Backups](backups.md). Restore the database through the admin, restore the matching media files, and copy `/data/secrets` when moving to a new volume. A stopped-container copy of the whole `/data` volume is also a consistent backup, but a copy taken while PostgreSQL is running is not.

## Operating limits

- One container and one server only; do not run a second container on the volume.
- Small sites: rendering, PostgreSQL, background jobs and static builds share one allocation. Give the container at least the combined memory guidance in [Server requirements](server-requirements.md), and measure the site before reducing it.
- Static builds need temporary disk space in the container filesystem as well as the final output in `/data`.
- The renderer is rebuilt at every container start so canonical URLs and media settings match the runtime environment. Nothing is downloaded during that build.
- PostgreSQL listens only on a Unix socket inside the container. External database tools are not part of this layout.

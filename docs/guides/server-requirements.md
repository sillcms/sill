# Server requirements

Use this guide to choose the first CPU, memory and disk allocation for a Sill deployment. The numbers are starting points for the current code, not capacity guarantees: page size, media size, editor activity and cache hit rate change the result. Measure your own site with the commands at the end before committing to a smaller allocation.

Memory figures use MiB or GiB (1024-based). Disk figures use GiB. `vCPU` means one virtual CPU on the host; a fast desktop core and a cloud vCPU are not identical, so keep the headroom described below instead of copying the measured request rates as a promise.

## Requirements by service

The [one-container layout](one-container.md) runs the Go server, renderer, PostgreSQL and static builds in one allocation. For a small site, start with 2 vCPU, 2 GiB memory and 10 GiB disk, plus content growth. Measure the container as one service; a static build temporarily adds its own CPU, memory and disk use.

The minimum is the smallest practical production allocation with the default configuration and low traffic. The recommended column is the starting allocation with headroom for the default page cache, background jobs and ordinary traffic bursts. Disk is the runtime baseline before the content data described in [Disk planning](#disk-planning).

| Service | Minimum | Recommended | Must it be public? | What drives the number |
| --- | --- | --- | --- | --- |
| Go API and front door | 1 vCPU, 384 MiB memory, 1 GiB disk | 2 vCPU, 768 MiB memory, 10 GiB disk plus data volumes | The front door (`SITE_LISTEN_ADDR`) is public. The admin/internal API (`LISTEN_ADDR`) is not. | Measured idle memory was 21.6 MiB. `PAGE_CACHE_MAX_MB` defaults to 256 MiB per API instance and is the largest memory driver; cached pages stay fresh for 1 minute to 1 hour by default, depending on [their kind](caching-and-publishing.md#cache-lifetimes), while resized image entries can be cached for up to one year because a transform URL's bytes do not change. The measured API peak was 41.1 MiB before filling that cache. The database pool opens up to 20 connections (`pool_max_conns` in `DATABASE_URL` changes that). River adds background work: 2 default workers, 4 webhook workers, 2 for webhook tests, 2 for deliveries that are sent again, and 1 worker for each of deploys, scheduling, exports, imports and backups. Backups, exports, local media and uploads write the data volumes; `MEDIA_MAX_MB` (10 MiB by default) caps one upload, not the library. The measured API image was 80.5 MB. The 384 MiB minimum is the 256 MiB cache allowance plus 128 MiB for the process and jobs; the recommended memory doubles it, and 2 vCPU covers the highest measured cache-hit peak of 1.13 Docker CPUs with headroom. |
| Astro renderer | 1 vCPU, 384 MiB memory, 1 GiB disk | 2 vCPU, 768 MiB memory, 2 GiB disk | No. Keep it on a private address for `RENDER_ORIGIN_URL`. | Measured idle memory was 25.3 MiB. In the uncached-page test it peaked at 214.5 MiB and 148.5% of one Docker CPU while rendering text pages. Image resizing can cost more: each transform decodes the original image, only the fixed site widths are accepted, at most 4 transforms run at once, and the front door admits at most 120 uncached image copies per client each minute. The measured renderer image was 514 MB. The 384 MiB minimum is 1.5× the measured 214.5 MiB peak, rounded up to a 128 MiB increment; the recommended memory doubles it, and 2 vCPU is the whole-CPU allocation above the measured 1.49 Docker CPUs. In static mode this service is not needed for ordinary page visits, but it is required when `PUBLIC_INTERACTIVE_ORIGIN` serves visitor comment forms. |
| PostgreSQL | 1 vCPU, 512 MiB memory, 2 GiB disk | 2 vCPU, 1 GiB memory, 20 GiB disk plus content growth | No. Keep it on a private network. | Measured idle memory was 46.7 MiB and the load-test peak was 72.3 MiB. The 512 MiB minimum leaves room for PostgreSQL's 128 MiB default `shared_buffers`, connections from the API pool, River's tables and maintenance work. Content size, full-text indexes, migrations, vacuuming, WAL and backup CPU drive growth. The seeded 252-entry database measured 13.6 MB; its PostgreSQL data directory measured 54.0 MB including database-system files and WAL. The recommended memory doubles the minimum; 2 vCPU leaves query capacity while backup, vacuum or migration work uses CPU. |
| Optional Redis page cache | 1 vCPU, 128 MiB memory, 1 GiB disk | 1 vCPU, 512 MiB memory, 1 GiB disk | No. Keep it on a private network. | Redis 8 measured 7.6 MiB idle. After 250 small pages were cached, Redis reported 3.5 MB used and the container RSS measured 16.9 MiB because of allocator and process overhead. The recommended 512 MiB allocation assumes `maxmemory` is 256 MiB, the same cache capacity as the API's default memory cache, with room for allocator overhead. Set the eviction policy to `volatile-lru`; the page cache is disposable and does not need backups. The 128 MiB minimum is the next common allocation above the measured warm RSS and suits only a small `maxmemory`; 1 vCPU is above the measured 0.34 Docker CPUs. |
| Optional S3-compatible media storage | 0 vCPU and 0 memory on your machines; storage for 1× the current media bytes | 0 vCPU and 0 memory on your machines; a storage budget for 2× the current media bytes | The bucket itself does not need to be public. If `MEDIA_PUBLIC_URL` is set, that media origin or CDN is public. | A managed object store does not run on your VM, so there are no vCPU or memory numbers to allocate. The 2× budget is one copy of the current library plus the same amount again for growth, signed-upload `pending/` objects until cleanup, and versions the bucket keeps; adjust it when lifecycle retention or a measured growth rate says otherwise. `MEDIA_MAX_MB` caps one upload at 10 MiB by default, not the library. If you self-host the object store, size that server from its own implementation's documentation. |
| Static build when `SITE_RENDER_MODE=static` | 1 vCPU, 512 MiB memory, 1 GiB disk | 2 vCPU, 1 GiB memory, 5 GiB disk plus retained output | No. The build is a batch job run by the API, not a public service. | A 278-page measured build used a 377.3 MiB memory peak and finished in 4.82 seconds, using 2.18 CPU seconds (0.45 CPU on average). The build needs the `web/` checkout and dependencies; the measured dependency directory was 194 MiB. The measured output was 2.3 MiB of file bytes and 3.9 MiB of disk blocks per build, and Sill keeps the newest three builds. Media-heavy sites need more memory and output disk. The 512 MiB minimum is the common allocation above the measured peak; the recommended memory doubles it. One vCPU is above the measured average CPU use, and 2 vCPU leaves headroom for parallel build work. This capacity is an additional peak requirement on the machine or container that runs the API; the stock API image does not include the web checkout or Bun. |

When `PAGE_CACHE=redis`, subtract most of the 256 MiB memory-cache allowance from each API instance and allocate it to Redis instead. The API still needs memory for in-flight pages, River jobs, media proxying and request concurrency.

## Deployment sizes

These layouts are starting points. The larger layouts split the parts that measurements show working hardest: the renderer for uncached traffic, the API for cache hits, and PostgreSQL for misses and writes.

| Size | Services and placement | Recommended starting specs |
| --- | --- | --- |
| Small site on one machine | One Docker host runs PostgreSQL, one Go API/front door and one Astro renderer. Media, backups and exports are local volumes. No Redis, S3 or CDN is required. Expose only the front door through a TLS proxy. | 2 vCPU, 4 GiB memory, 40 GiB disk. Two vCPU cover the measured cache-hit API peak with headroom for rendering and maintenance on a low-traffic site; memory rounds the sum of the service recommendations up to a common machine size. The disk figure is a starting volume, not a content estimate; calculate real growth from [Disk planning](#disk-planning). |
| Busier site | Put the API/front door and renderer on one application machine. Move PostgreSQL to a managed database or a separate database machine. Move media to S3 when the media library is large or must survive replacing the application machine. Put a CDN in front when most traffic is anonymous cache hits. | Application machine: 4 vCPU, 4 GiB memory, 40 GiB disk. PostgreSQL: 2 vCPU, 2 GiB memory, 50 GiB disk. Use provider object storage for media. Four application vCPU are the common machine size above the measured 2.7 Docker CPUs used together in the concurrency-25 uncached test. |
| High traffic or several API instances | Run two or more API/front-door instances behind the public load balancer. Run two or more stateless renderer instances behind the private address in `RENDER_ORIGIN_URL`, usually a private load balancer. Use managed PostgreSQL, Redis for the shared page cache, S3 for media and a CDN in front. `EXPORT_DIR`, `BACKUP_DIR` and, in static mode, `STATIC_OUTPUT_DIR` must be storage every API instance can read. | Each API instance: 2 vCPU, 1 GiB memory. Each renderer instance: 2 vCPU, 1 GiB memory. PostgreSQL: 4 vCPU, 4 GiB memory, 100 GiB disk. Redis: 1 vCPU, 1 GiB memory or the managed equivalent. Start with two API and two renderer instances; scale renderer count from uncached render CPU and API count from cache-hit CPU. |

The API count is not a substitute for renderer capacity. With the in-memory cache, every API instance has its own copy; with Redis, one instance's render can serve all instances. In both modes a burst of uncached pages still reaches the renderer, so scale the renderer from uncached traffic rather than total traffic.

CPU and memory figures in the deployment table come from the measured peaks and per-service recommendations. Disk figures are operational starting volumes only; no benchmark of one seed data set can derive another site's media library or database growth, so use the formulas in [Disk planning](#disk-planning) after the first backup, export and static build.

## When to split a service out

### Managed PostgreSQL

Move PostgreSQL out when you need managed backups, failover, storage growth or a database that survives replacing the application machine. Point every API instance at it with `DATABASE_URL`. Keep the database private; only the API needs to connect.

Several API instances share the same database. Each opens up to 20 connections unless `pool_max_conns` in `DATABASE_URL` says otherwise, so plan the database's connection limit for that number times the instances, plus the connections `pg_dump` and your own tools use. PostgreSQL's default limit is 100. See [Database connections](../reference/configuration.md#database-connections).

### Redis page cache

Use Redis when more than one API instance serves the site and you want a render made by one instance to be cached for all of them. A Redis-compatible Valkey server uses the same setting, but the measurements below are from Redis 8:

```dotenv
PAGE_CACHE=redis
PAGE_CACHE_REDIS_URL=redis://<redis-host>:6379
```

Set a memory bound on Redis with `maxmemory` and use the `volatile-lru` eviction policy. The purge keys have no expiry and are not evicted by that policy; cached pages do expire. Correct invalidation does not depend on Redis: several instances using `PAGE_CACHE=memory` still purge their own caches through PostgreSQL LISTEN/NOTIFY. Redis is for hit rate and reduced duplicate rendering, not correctness.

### S3 media storage

Move media to S3-compatible object storage when the media library outgrows one machine, when several API instances need shared media, or when replacing the application machine must not require a media restore. Turn it on with:

```dotenv
MEDIA_DRIVER=s3
MEDIA_S3_BUCKET=<bucket>
MEDIA_S3_ACCESS_KEY_ID=<access-key>
MEDIA_S3_SECRET_ACCESS_KEY=<secret-key>
# For a non-AWS endpoint or non-default region:
MEDIA_S3_ENDPOINT=<endpoint>
MEDIA_S3_REGION=<region>
```

Use `MEDIA_PUBLIC_URL` when a public bucket domain or CDN serves the objects directly. Without it, the front door streams media from the bucket and the bucket stays private. See [Media storage](media-storage.md) for credentials, CORS and migration.

### CDN in front

Put a CDN in front of the front door when anonymous cache hits dominate traffic or visitors are far from the origin. The front door already sends shared-cache lifetimes and cache-tag headers. To purge the CDN on publish, enable the CDN publisher and configure its purge endpoint:

```dotenv
PUBLISHERS=cache,cdn
CDN_PURGE_URL=<purge-endpoint>
CDN_PURGE_AUTH=<secret-header-value>
```

Omit `CDN_PURGE_AUTH` when the purge endpoint does not need authentication. For a CDN that cannot purge by tag, use the URL-mode and full-purge settings documented in [Caching and publishing](caching-and-publishing.md#purging-a-cdn). The core variables are in [Configuration](../reference/configuration.md).

### Static mode

Static mode removes renderer traffic from the visitor path but not the API or PostgreSQL. Enable it with `SITE_RENDER_MODE=static` and `PUBLISHERS=static`; the build settings are `STATIC_OUTPUT_DIR`, `WEB_DIR` and `STATIC_BUILD_CMD`. With several API replicas, `STATIC_OUTPUT_DIR` must be shared storage because one replica builds and every replica serves the result. See [Hosting](hosting.md#static-mode).

## Disk planning

### Database

Measure the database itself rather than estimating only from entry count:

```sql
SELECT pg_size_pretty(pg_database_size(current_database()));
```

The benchmark database held 252 short entries in 13.6 MB, but the whole PostgreSQL data directory already used 54.0 MB. The difference is database-system data, indexes, WAL and free space. Disk growth comes from entry bodies and revisions, media metadata, users and sessions, redirects, not-found hits, River jobs and indexes. Keep enough free space for vacuuming, migrations and temporary query storage; do not fill the data volume.

### Media

Local media disk use is the sum of the uploaded files in `MEDIA_DIR`. `MEDIA_MAX_MB` is only the largest single upload, 10 MiB by default. Back up local media with the database. With `MEDIA_DRIVER=s3`, those bytes are in the bucket instead; bucket versioning, replication and lifecycle retention add their own copies.

Resized visitor images are not additional originals. In live mode they are cached in the page cache; in static mode they are files in the static output and the reusable `astro-cache` directory.

### Backups

Admin backups are compressed PostgreSQL dumps in `BACKUP_DIR`; they do not include media files. The measured 13.6 MB benchmark database produced a 291,302-byte compressed dump with `scripts/backup.sh`, which uses the same custom format and compression level as the admin backup worker. Compression varies widely, so measure the first real backup and use its size for planning.

`BACKUP_RETENTION` defaults to `720h` (30 days). With `BACKUP_INTERVAL=24h`, plan for about 30 scheduled files:

```text
backup disk ≈ (BACKUP_RETENTION ÷ BACKUP_INTERVAL) × measured compressed dump size
```

Manual backups and the automatic pre-restore backup add files outside that schedule. The retention job deletes expired files hourly. Copy at least one backup outside the machine or bucket failure domain; a backup volume beside the database is not the whole backup plan. See [Backups](backups.md).

### Exports and imports

Admin export files live in `EXPORT_DIR` and expire seven days after they finish. A measured JSON-lines export of the same 252 entries was 472,696 bytes, about 1.9 KiB per entry before media. WXR output, richer content and included media change that size. Plan for the number of exports editors can start in seven days:

```text
export disk ≈ exports per seven days × measured export size
```

An export with `include_media` is a zip containing the referenced media files, so include those bytes in the estimate. WordPress import uploads also live in `EXPORT_DIR` under `wordpress-imports/`; those upload files do not expire, so count every retained upload. Every API replica must see the same `EXPORT_DIR`.

### Static output

Sill keeps the newest three static builds under `STATIC_OUTPUT_DIR/builds/` and switches `current` atomically. Plan for:

```text
STATIC_OUTPUT_DIR disk ≈ 3 × largest build + astro-cache
build host disk also needs the web checkout and its dependencies
```

The measured build output was 2.3 MiB of file bytes, or 3.9 MiB of disk blocks, for 278 small text pages, while the measured web dependency directory was 194 MiB. Images dominate the difference on a real media-heavy site. Failed builds remove their partial output.

## How the numbers were measured

Measurements were taken on 2026-12-13 from repository revision `9b9bdc73` on an Apple M2 Pro machine: arm64, 12 CPU cores, 16 GiB RAM. Docker had 12 CPUs and a 7.816 GiB memory limit. The Docker CPU percentages below use Docker's convention that 100% is one CPU. Memory is container RSS sampled repeatedly with `docker stats` during the load; short tests can miss a brief spike, so use these as observed lower bounds.

The compose stack ran PostgreSQL, the Go API/front door and the Astro server renderer. The seed was 252 published entries: a home page, an about page and 250 posts with four paragraphs each. No entry had a cover image. `PUBLIC_API_RATE` was raised to 100,000 per minute for the capacity test so one benchmark client did not hit the default 120 requests per minute rate limit.

The measurement environment used `APP_ENV=development`, `SITE_URL=http://localhost:8083`, host ports 5446 for PostgreSQL, 8799 for the internal API, 8083 for the front door and 4325 for the renderer, a random `POSTGRES_PASSWORD`, and a random `SESSION_ENCRYPTION_KEY` made with `openssl rand -hex 32`. `PAGE_CACHE` stayed at its default `memory` except in the separate Redis measurement.

Create `entries.jsonl` in the CLI import format with the seed described above; the exact wording does not matter when the entry count and paragraph sizes stay similar. Then start and seed a disposable stack with commands equivalent to:

```sh
docker compose --env-file .env.bench -p sill-bench --profile app up -d --build
cd api
DATABASE_URL='postgres://cms:<password>@localhost:5446/cms' go run ./cmd/sill entries import ../entries.jsonl
```

Measure idle memory and image sizes with:

```sh
docker stats --no-stream
docker images --format '{{.Repository}}:{{.Tag}} {{.Size}}'
```

The idle measurements after startup and warm-up were:

| Container | Memory |
| --- | ---: |
| Go API/front door | 21.6 MiB |
| Astro renderer | 25.3 MiB |
| PostgreSQL | 46.7 MiB |
| Redis 8, before use | 7.6 MiB |

Cached-page load used ApacheBench against one page after warming it:

```sh
ab -n 10000 -c 10 http://localhost:8083/blog/bench-post-001/
```

Uncached-page load used distinct post URLs with a query string. The front door did not cache a page request with a query when this was measured; it does today, so set `PAGE_CACHE=off` to repeat the test. One `ab -c 1` process per distinct URL ran at once; the commands had this shape:

```sh
for i in 1 2 3 4 5 6 7 8 9 10; do
  slug=$(printf 'bench-post-%03d' "$i")
  ab -n 100 -c 1 "http://localhost:8083/blog/${slug}/?bench=${i}" &
done
wait
```

Public API load used one warmed entry route:

```sh
ab -n 10000 -c 10 http://localhost:8083/api/public/v1/entries/post/en/bench-post-001
```

Database, backup and export sizes used commands equivalent to:

```sh
export DATABASE_URL='postgres://cms:<password>@localhost:5446/cms'
psql "$DATABASE_URL" -c 'SELECT pg_database_size(current_database())'
docker exec sill-bench-postgres-1 du -sb /var/lib/postgresql/data
scripts/backup.sh bench-backups
wc -c bench-backups/*.dump
cd api
go run ./cmd/sill entries export --lang en > entries-export.jsonl
wc -c entries-export.jsonl
```

The table below shows the results. For the multi-client uncached rows, requests/sec is completed requests divided by the wall time of the parallel workers, and mean latency is the request-count-weighted mean of the workers' means:

| Load | Concurrency | Requests/sec | Mean latency | Relevant peaks during the test |
| --- | ---: | ---: | ---: | --- |
| Cached page | 1 | 1,325 | 0.755 ms | API 29.7 MiB, 20.1% CPU |
| Cached page | 10 | 6,556 | 1.525 ms | API 30.9 MiB, 39.5% CPU |
| Cached page | 50 | 4,826 | 10.360 ms | API 32.4 MiB, 72.8% CPU |
| Uncached page | 1 | 145 | 6.774 ms | renderer 56.3 MiB, 12.4% CPU |
| Uncached page | 10 | 405 | 16.114 ms | renderer 192.8 MiB, 64.9% CPU; PostgreSQL 70.5 MiB |
| Uncached page | 25 | 702 | 24.978 ms | renderer 214.5 MiB, 148.5% CPU; API 41.1 MiB, 83.0% CPU; PostgreSQL 72.3 MiB, 36.2% CPU |
| Public API entry | 1 | 1,099 | 0.910 ms | API 40.6 MiB |
| Public API entry | 10 | 7,583 | 1.319 ms | API 38.5 MiB, 24.9% CPU |
| Public API entry | 50 | 7,465 | 6.698 ms | API 39.8 MiB, 71.4% CPU |

Every row had zero failed requests and zero non-2xx responses. ApacheBench itself becomes part of the bottleneck at high concurrency on one client machine, and the benchmark pages were small text pages. Treat the thousands of cache hits per second as evidence that cache hits are cheap, not as a promise for a slower cloud VM or larger page.

Redis was measured separately with `redis-server --maxmemory 256mb --maxmemory-policy volatile-lru`. After 250 post pages were cached, Redis reported 3.5 MB used and its container RSS measured 16.9 MiB. A 20,000-request, concurrency-50 cached-page test reached 4,964 requests/sec with 10.072 ms mean latency; Redis peaked at 34.3% CPU and the API at 112.8% CPU. One hot key is a narrow Redis test; memory grows with the number and size of distinct pages.

The static build ran on the host because the stock API image does not contain the `web/` checkout and Bun. It used commands equivalent to:

```sh
cd web
OUTPUT=static \
CMS_API_URL=http://127.0.0.1:8799 \
SITE_URL=http://localhost:8083 \
CMS_MEDIA_URL=http://127.0.0.1:8083 \
ASTRO_OUT_DIR="$PWD/bench-static" \
/usr/bin/time -l bun run build
```

The build wrote 278 pages in 1.32 seconds; the whole command took 4.82 seconds. `/usr/bin/time -l` reported a 395,657,216-byte maximum resident set size, 377.3 MiB. The output held 556 files totaling 2,437,881 bytes, 2.3 MiB of file bytes; `du` reported 4,024 KiB, 3.9 MiB of disk blocks. On Linux, use `/usr/bin/time -v` for the same maximum-resident measurement.

## Measure again before resizing down

Repeat the measurement on infrastructure like the production host, with production-like content and media. Keep the same benchmark client for comparisons. Watch these first:

- renderer memory and CPU on uncached pages;
- API memory as the page cache fills toward `PAGE_CACHE_MAX_MB`;
- PostgreSQL CPU, memory, disk growth and pool saturation on cache misses and writes;
- Redis memory and eviction count when the shared cache is enabled;
- static build memory, duration and output size after media-heavy pages are added.

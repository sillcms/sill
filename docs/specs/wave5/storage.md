# S3-compatible media storage: AWS S3, Cloudflare R2 and others (#20)

Today media lives on local disk (`MEDIA_DRIVER=local`). Add a second driver for any S3-compatible bucket, so a site can keep media in AWS S3, Cloudflare R2, MinIO or similar and serve it from a CDN. Lessons taken from GitCMS's production media guides (R2 and S3):

- The **API endpoint** (signed operations) and the **public URL** (what visitors fetch) are different settings; never use one for the other.
- One bucket per site and environment, a key scoped to that one bucket, credentials only in the environment.
- An optional **path prefix** inside the bucket.
- Browser uploads go straight to the bucket with a **signed upload URL**; the bucket's CORS allows only the admin origin and exposes `ETag`.
- R2's `r2.dev` URL is for testing only; production uses a custom domain.

The same library already runs in production in our event-planner API (`apps/api/internal/services/storage/storage.go`), and its lessons are folded in below. Event-planner stored full CDN URLs and later needed a `PublicHost()` helper to recognise its own links; that is why, unlike GitCMS, content here keeps storing site paths (`/media/2026/12/<id>.png`), never a bucket or CDN host, so moving storage or changing the CDN never rewrites content.

## Build

1. **Settings** (`api/internal/config`, `docs/reference/configuration.md`, `.env.example`):
   - `MEDIA_DRIVER=s3`
   - `MEDIA_S3_ENDPOINT`: the S3 API host. Empty means AWS for `MEDIA_S3_REGION`. R2: `https://<account-id>.r2.cloudflarestorage.com`.
   - `MEDIA_S3_REGION` (R2: `auto`), `MEDIA_S3_BUCKET`, `MEDIA_S3_PREFIX` (optional, no leading or trailing slash), `MEDIA_S3_ACCESS_KEY_ID`, `MEDIA_S3_SECRET_ACCESS_KEY`, `MEDIA_S3_PATH_STYLE` (`true` for MinIO and some providers).
   - `MEDIA_PUBLIC_URL`, optional: a CDN or custom domain that serves the bucket's objects, for example `https://assets.example.com`.
   - Startup fails with a clear message when `MEDIA_DRIVER=s3` and the bucket or credentials are missing. Do not fail on `BucketExists`: R2 tokens scoped to one bucket cannot call it; log a warning instead. The secret never reaches a log line or an error a client can see.
2. **Driver** `storage.S3` in `api/internal/storage/s3.go`, implementing the existing `Driver` interface (`Put`, `Open`, `Delete`; `Open` maps a missing object to `ErrNotFound`. minio's `GetObject` is lazy and only fails on the first read, so `Open` calls `Stat` (or reads the first bytes) before returning; a deleted file must give the front door a 404, never a 500. `Put` with an unknown size (`size < 0`) uses multipart with a 16 MiB part size, since R2 rejects parts under 5 MiB, and a failed upload is aborted so no partial object stays). Object key = prefix + the same key the local driver uses. `Put` sets `Content-Type` from the sniffed type and `Cache-Control: public, max-age=31536000, immutable` (keys contain the media id, so a key never changes content).
   Dependency allowed: `github.com/minio/minio-go/v7`. It is one module that speaks to AWS, R2 and MinIO and does presigning; read its docs (`minio.New`, `PutObject`, `GetObject`, `RemoveObject`, `PresignedPutObject`). Say in your report why you chose it if you pick another.
3. **Serving.** The front door keeps answering `/media/*`:
   - Without `MEDIA_PUBLIC_URL`, it streams the object from the bucket (the bucket can stay private), with the same headers and conditional-request handling as the local driver.
   - With it, it answers `301` to `MEDIA_PUBLIC_URL` + `/` + the object key (prefix included), so old `/media/` links keep working.
   - The renderer: `web/src/lib/media.ts` (`mediaSrc`) already resolves `/media/` paths against a media origin for `astro:assets`. Make sure resized images still work with a public URL, by adding its host to `image.remotePatterns` when `MEDIA_PUBLIC_URL` is set at build time. Raw (not resized) links may use the public URL directly. Static builds work in both cases.
4. **Signed uploads**, for the admin app and agents. `POST /api/v1/admin/media/uploads` (capability `media:upload`) takes `{filename, content_type, size}`, checks the type against the same allow-list as uploads and the size against `MEDIA_MAX_MB`, creates the media row in a pending state, and returns `{id, upload_url, method: "PUT", headers, expires_at}`: a presigned PUT valid for 15 minutes with `Content-Type` signed into it (`PresignHeader`, since `PresignedPutObject` signs no headers). A presigned PUT cannot cap the size and R2 has no POST policy, so `complete` also checks the object's size with `StatObject`.
   `POST /api/v1/admin/media/uploads/{id}/complete` then checks that the object exists, re-sniffs its first bytes, checks the size against `MEDIA_MAX_MB`, and makes the row live; a type or size failure deletes the object and fails with 422. Pending rows older than 24 hours are removed by a River job, objects included. If this needs a column or table, it is a new migration with the next free number, and the owner merges it. With `MEDIA_DRIVER=local` these endpoints answer 501.
5. **Docs:** `docs/guides/media-storage.md` covers:
   - Local, S3 and R2 setup, with the endpoint and public URL as separate settings.
   - The least-privilege policy (`s3:GetObject`, `s3:PutObject`, `s3:DeleteObject`, `s3:ListBucket` on the one bucket) and R2's "Object Read & Write" token scoped to one bucket.
   - The CORS JSON (admin origin only, methods `GET HEAD PUT`, expose `ETag`, max age 3600).
   - Custom domain, not `r2.dev`; separate buckets for staging and production.
   - Moving existing local files into a bucket: `aws s3 sync ./data/media s3://<bucket>/<prefix>/` or `rclone`. The keys stay the same, so content needs no change.
6. **Tests:**
   - Driver tests against MinIO, from a `minio` service in `docker-compose.yml` under a `test` profile, run only when `TEST_S3_ENDPOINT` is set. They cover round-trip, prefix, a missing object giving `ErrNotFound`, and that `Cache-Control` is set.
   - Unit tests for key and URL building, for config validation, and for the front door's stream and redirect modes, using a fake driver.

This adds a dependency, changes media serving at the front door and may add a migration, so the owner merges it.

## Done when

Uploading, serving, resizing and deleting all work with `MEDIA_DRIVER=s3` against MinIO in compose, `MEDIA_PUBLIC_URL` redirects old links, signed uploads work end to end, and `scripts/check.sh` passes.

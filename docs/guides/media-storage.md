# Media storage

Uploaded media use server-generated keys such as `2026/12/<uuid>.png`, where `<uuid>` is the media id; a browser (signed) upload adds a directory per completion attempt, as in `2026/12/<attempt>/<uuid>.png`. The file name is always the media id, because the front door and the site take an image's `media:<id>` cache tag from it. The public path is `/media/<key>` whether the object lives on local disk or in an S3-compatible bucket. JPEG, PNG, GIF, WebP, AVIF and PDF files are accepted; bytes are sniffed again after upload rather than trusting a filename or browser type. JPEG, PNG, GIF and WebP files are stored with only the parts that draw the picture. AVIF metadata cannot be removed without rewriting the container, so an AVIF carrying EXIF, XMP, other embedded MIME metadata or a part Sill does not know is refused; strip it before upload. PDF files are stored as they are, with their author, program and dates; remove those before upload when visitors should not see them.

## Replacing a file

"Replace file" on the file detail panel, or `PUT /api/v1/admin/media/<id>/file` with a multipart `file`, overwrites the bytes at the file's own key. The id, address, filename, alt text and captions in every language, folder and uploader stay; size, dimensions, hash and placeholder follow the new file, and the focal point goes back to the centre. The new file must be the same type as the old one (a JPEG cannot replace a PNG), and the old bytes are gone once the replacement is done. When another replacement or an import changes the file while the server is handling this one, this one is refused with `409` and the file stays as the other one left it. A replacement that finished before the server began with this request is overwritten: the check protects against work that overlaps, not against an editor who had not seen the newer file. The replace purges the file's `media:<id>` tag and, on a URL-mode CDN, its `/media/` URL and resized image URLs, so pages show the new file once their caches refresh without a new publish.

If the storage or the database fails during a replacement, the file and its record stay in step: either the replacement is finished, or the old file is put back and the request answers with an error. When the server can do neither, for example because the storage stops answering, the error says that the file may or may not have been replaced.

Until a replacement is settled, a copy of the old file stays under `pending/replace/` in `MEDIA_DIR` or the bucket. The cleanup job, which runs every hour and when the server starts, finishes what an error or a stopped server left there. It leaves a copy that is younger than 4.5 minutes for the next run, because the replacement that made it may still be running. It compares the stored file with the `sha256` of its row in the `media` table, puts the old file back if they differ, purges the cached copies and then deletes the copy. When the old file was already missing before the replacement, a short text file stands in for the copy, and the new file is deleted again if the replacement was not saved, so the file is missing as before. Replacing the file again settles it too. When neither the file nor the copy matches the row, for example because the file was damaged before the replacement, the job changes nothing and its error in the server log names the copy. Replace the file again in that case. One run works on these copies for at most 4 minutes and the next run goes on from there, so a copy whose storage does not answer does not hold up the others.

Because the bytes at a key can change, originals are served with `Cache-Control: public, max-age=0, must-revalidate` and an `ETag` and `Last-Modified`, so browsers and CDNs check back and usually get a `304`. On S3, objects get the same header when they are uploaded or replaced; objects stored by earlier versions keep `immutable` until they are replaced. A browser that already holds a resized `/_image/` copy can show it until that copy expires.

## Local disk

Local storage is the default and is enough for a single small server:

```dotenv
MEDIA_DRIVER=local
MEDIA_DIR=./data/media
MEDIA_MAX_MB=10
```

Back up `MEDIA_DIR` with the database. In Docker, keep it on a persistent volume. Local storage does not support signed browser uploads; those endpoints return `501`.

## S3-compatible storage

Set the driver and bucket credentials:

```dotenv
MEDIA_DRIVER=s3
MEDIA_S3_ENDPOINT=s3.eu-central-1.amazonaws.com
MEDIA_S3_REGION=eu-central-1
MEDIA_S3_BUCKET=example-media-prod
MEDIA_S3_PREFIX=site
MEDIA_S3_ACCESS_KEY_ID=...
MEDIA_S3_SECRET_ACCESS_KEY=...
MEDIA_S3_PATH_STYLE=false
```

`MEDIA_S3_BUCKET`, the access key and the secret are required at startup. Keep the secret only in the API environment; it is not sent to browsers and is removed from the environment given to third-party static-build code. The optional prefix must not start or end with `/`. Use one prefix or bucket per site when several sites share account credentials.

The endpoint is the S3 API endpoint, not the address visitors use. A bare host uses HTTPS. For a local S3-compatible server or another HTTP-only endpoint, include the scheme and usually enable path-style addressing:

```dotenv
MEDIA_S3_ENDPOINT=http://localhost:9490
MEDIA_S3_REGION=us-east-1
MEDIA_S3_PATH_STYLE=true
```

## Cloudflare R2

Create separate staging and production buckets, for example `example-media-staging` and `example-media-prod`. Create one API token per environment with object read/write permission scoped only to that bucket. R2 uses:

```dotenv
MEDIA_DRIVER=s3
MEDIA_S3_ENDPOINT=https://<account-id>.r2.cloudflarestorage.com
MEDIA_S3_REGION=auto
MEDIA_S3_BUCKET=example-media-prod
MEDIA_S3_ACCESS_KEY_ID=...
MEDIA_S3_SECRET_ACCESS_KEY=...
MEDIA_S3_PATH_STYLE=false
```

Use a custom domain such as `media.example.com` for public delivery. Do not use the `r2.dev` development domain for a production site. Configure the custom domain on the bucket and set:

```dotenv
MEDIA_PUBLIC_URL=https://media.example.com
```

The endpoint and public URL are deliberately separate: the endpoint is the private S3 API used for writes, stats and signed uploads; the public URL is only the visitor-facing CDN origin. Without `MEDIA_PUBLIC_URL`, the front door streams objects from the bucket. With it, `/media/<key>` returns a 301 redirect to `<MEDIA_PUBLIC_URL>/<prefix>/<key>`. PDFs are stored with `Content-Disposition: attachment`, so a public bucket host downloads them instead of rendering them on its origin; objects uploaded before this change keep their old headers.

Browser uploads land under `pending/` and are copied to their final key only after the server checks their size and type; `/media/pending/...` is never served. Each signed URL is valid for 15 minutes and signs `Content-Length`, so the bucket refuses a body of any size other than the one declared when the grant was created. Checking and copying the file has 4 minutes, enough for 10 MiB at 1 Mbit/s; past that the request fails and the upload stays pending, so it can be completed again. The hourly cleanup job deletes `pending/` objects older than 15 minutes that no pending upload owns, including a body written to a grant URL again after its upload completed. When a CDN or public bucket serves objects directly, do not expose the `pending/` prefix (for R2, a custom-domain WAF rule or a bucket path restriction).

Do not add a lifecycle rule that deletes everything under `pending/`. The copies under `pending/replace/` are the only way back to the old file after a failed replacement, and the cleanup job deletes each one when it is no longer needed. If you want the bucket to expire abandoned uploads too, limit the rule to the prefix `pending/2`, with `MEDIA_S3_PREFIX` in front of it when you set one: uploads are stored by year, as in `pending/2026/12/`, so the rule does not reach the copies.

Replacing a file in a bucket uploads the new one under `pending/` first, copies the old one to `pending/replace/` and then copies the new one to the file's key, all inside the bucket, so entries that use the file can be saved during the upload. Both temporary files are deleted at the end, with one exception: the copy of the old file stays until the cleanup job when the storage answered the write of the new file with an error, or when putting the old file back failed. The bucket's S3 API has to support `CopyObject`, which needs no permission beyond reading and writing objects.

Deleting a file removes it from the CMS at once and its stored object in a background job, which retries while the storage does not answer. When that job runs out of attempts, an hourly job starts it again until the object is gone, and logs `media.object_delete_retried` as a warning each time. Until then the file stays readable at its old URL.

## Least-privilege bucket policy

The CMS needs object operations and listing only; it does not need bucket deletion, lifecycle administration, or permission changes. For AWS S3, scope the policy to one bucket (and narrow the object prefix when one is used):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["s3:ListBucket"],
      "Resource": "arn:aws:s3:::example-media-prod",
      "Condition": {"StringLike": {"s3:prefix": ["site/*"]}}
    },
    {
      "Effect": "Allow",
      "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"],
      "Resource": "arn:aws:s3:::example-media-prod/site/*"
    }
  ]
}
```

If the prefix is empty, use `arn:aws:s3:::example-media-prod/*` and remove the prefix condition. For R2, use an "Object Read & Write" token scoped to the one bucket. Some tokens cannot call bucket-level APIs; startup only warns when the optional bucket-exists check is not permitted and continues.

`s3:ListBucket` also decides what a missing file looks like. Without it, AWS S3 answers `403 Access Denied` instead of `404`, and a static build cannot tell a deleted upload from a refused read. The build then fails, keeps the last good one and logs that the credentials may not list the bucket.

## Browser upload CORS

Signed uploads are PUT requests from the admin browser directly to the bucket. Restrict CORS to the admin origin rather than `*`. Allow only `GET`, `HEAD` and `PUT`, and expose `ETag` so browser upload code can read it when needed. For example, with an admin at `https://cms.example.com`:

```json
[
  {
    "AllowedOrigins": ["https://cms.example.com"],
    "AllowedMethods": ["GET", "HEAD", "PUT"],
    "AllowedHeaders": ["content-type"],
    "ExposeHeaders": ["ETag"],
    "MaxAgeSeconds": 3600
  }
]
```

Do not widen `AllowedHeaders` unless the admin client is changed to send more signed headers. Create separate CORS rules on staging and production buckets for their respective admin origins.

## Moving existing local files

Media keys do not change during migration. Copy the existing local files into the bucket at the same keys, adding the configured prefix as a directory prefix:

```sh
aws s3 sync ./data/media "s3://example-media-prod/site/"
# or: rclone sync ./data/media r2:example-media-prod/site/
```

```text
local:  media/2026/12/<uuid>.png
bucket: site/2026/12/<uuid>.png   # when MEDIA_S3_PREFIX=site
```

After copying, verify a few objects through `/media/<key>`, then switch `MEDIA_DRIVER` to `s3` and restart. Keep the local copy until production has been verified. Existing database rows already contain the unprefixed key, so no database rewrite is needed.

## Integration tests

The compose file has an S3-compatible test server (RustFS) under the `test` profile:

```sh
docker compose --profile test up -d --wait s3
cd api
TEST_S3_ENDPOINT=http://localhost:9490 go test -p 1 ./internal/storage
```

The tests create a temporary bucket and skip cleanly when `TEST_S3_ENDPOINT` is unset.

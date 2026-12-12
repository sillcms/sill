# Media storage

Uploaded media use immutable, server-generated keys such as `2026/12/<uuid>.png`, where `<uuid>` is the media id; a browser (signed) upload adds a directory per completion attempt, as in `2026/12/<attempt>/<uuid>.png`. Replacing a file (`PUT /api/v1/admin/media/<id>/file`) stores the new bytes under a new key, `2026/12/<uuid>-<n>.png`, where `n` counts the replaces, and deletes the old object; bytes at a key never change. The file name is therefore always the media id, alone or followed by `-<n>`, because the front door and the site take an image's `media:<id>` cache tag from it, and the usage index and exports find the file by that id. Entries keep the key they were saved with: public entry responses and exports link the file's current key, whether the link is site-relative or an absolute URL on `SITE_URL`'s host (links to other hosts are left alone). A saved `width` and `height` are the editor's and stay, except that an image saved at the old file's natural size, the size the picker inserted, takes the new file's size in public entry responses; `media_past_keys` keeps each old key's natural size for that check. The public path is `/media/<key>` whether the object lives on local disk or in an S3-compatible bucket. JPEG, PNG, GIF, WebP, AVIF and PDF files are accepted; bytes are sniffed again after upload rather than trusting a filename or browser type.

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

Browser uploads land under `pending/` and are copied to their final key only after the server checks their size and type; `/media/pending/...` is never served. Each signed URL is valid for 15 minutes and signs `Content-Length`, so the bucket refuses a body of any size other than the one declared when the grant was created. The hourly cleanup job deletes `pending/` objects older than 15 minutes that no pending upload owns, including a body written to a grant URL again after its upload completed. When a CDN or public bucket serves objects directly, do not expose the `pending/` prefix (for R2, a custom-domain WAF rule or a bucket path restriction), and consider a lifecycle rule that deletes `pending/` objects after a day.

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

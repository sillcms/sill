# Outgoing webhooks

The CMS can POST a small JSON message to your own services whenever a public entry changes: a
search indexer, a newsletter tool, a chat notification. Administrators register endpoints through the
admin API; every delivery is signed, retried, and its last result is kept on the endpoint.

## Events

| Event | Sent when |
| --- | --- |
| `entry.published` | An entry becomes published, by an editor or by a scheduled publish |
| `entry.updated` | A published entry stays published and its title, body, SEO, slug, type or language changes |
| `entry.unpublished` | A published entry moves to draft, scheduled, private or trash |
| `entry.deleted` | A published entry is deleted |

Changes to entries that were never public send nothing, so drafts stay private.

## Registering an endpoint

Endpoints need the `webhooks:manage` capability, which only administrators have.

```sh
curl -X POST https://cms.example.com/api/v1/admin/webhooks \
  -H "Authorization: Bearer $CMS_TOKEN" -H "Content-Type: application/json" \
  -d '{"url":"https://hooks.example.com/cms","events":["entry.published","entry.deleted"],"secret":"a-long-random-secret"}'
```

- `url` must be an absolute `https://` URL without credentials.
- `events` is any non-empty subset of the four events above.
- `secret` is 16 to 256 characters. It signs every delivery and is never returned by the API.

`GET /api/v1/admin/webhooks` lists endpoints (`limit` defaults to 50, at most 100) with
`last_status`, `last_error` and `last_delivery_at`. `last_status` is `null` when the last attempt got
no HTTP response. `DELETE /api/v1/admin/webhooks/:id` removes an endpoint; deliveries already queued
for it are dropped. To change an endpoint, delete it and register it again.

## The request

```http
POST /cms HTTP/1.1
Content-Type: application/json
X-CMS-Event: entry.published
X-CMS-Delivery: 1234
X-CMS-Timestamp: 1765130000
X-CMS-Signature: sha256=...
X-CMS-Timestamp-Signature: sha256=...

{"event":"entry.published","entry_id":"0b6f…","type":"post","lang":"en","slug":"hello",
 "url":"https://example.com/blog/hello/","timestamp":"2026-12-07T18:00:00.123Z"}
```

The body never contains the entry's content: fetch the entry from the public API if you need it.
`url` is the entry's public URL built from `SITE_URL`; for `entry.unpublished` and `entry.deleted` it
is where the entry used to be. It is the language root for the entry chosen as its language's homepage
in Settings, and empty for an entry whose content type has no pages. Choosing another homepage changes
the address of both entries but sends no event. An entry in a language that is switched off has its
own address under that language's URL prefix, also when it is chosen as homepage. `timestamp` is when
the change was made. `X-CMS-Delivery` is the same on every retry of one delivery, so receivers can
ignore duplicates.

## Verifying a delivery

Deliveries are signed exactly like the deploy hook:

- `X-CMS-Timestamp-Signature` is `sha256=` and the hex HMAC-SHA256, keyed with the endpoint secret,
  of `X-CMS-Timestamp`, a `.`, and the raw body. Check it, then reject timestamps older than a few
  minutes so a captured request cannot be replayed.
- `X-CMS-Signature` is the same HMAC over the body alone, kept for receivers written for the deploy
  hook. It does not protect against replay.

```js
const expected = "sha256=" + crypto.createHmac("sha256", secret)
  .update(req.headers["x-cms-timestamp"] + ".").update(rawBody).digest("hex");
const fresh = Math.abs(Date.now() / 1000 - Number(req.headers["x-cms-timestamp"])) < 300;
```

When `CMS_SIGNING_KEY` is set, deliveries also carry a Web Bot Auth signature (`Signature-Agent`,
`Signature-Input`, `Signature`), as described in
[Caching and publishing](caching-and-publishing.md).

## Delivery, retries and limits

- Deliveries are River jobs on the `webhooks` queue, queued in the same transaction as the content
  change. A write that rolls back sends nothing, and a committed change is delivered even if the
  server restarts first.
- Any response other than 2xx, a timeout or a connection error is retried with River's backoff
  (attempt⁴ seconds plus jitter), up to 10 attempts over about five hours.
- One attempt may take at most 10 seconds. Redirects are not followed: a 3xx counts as a failure.
- The URL must resolve to a public address. Saving an endpoint whose host is a non-public IP
  address or `localhost` returns 422 on `url`. Loopback, private, link-local, CGNAT and other
  special-purpose ranges are also refused when the connection is made, so a DNS name that points
  inside your network is still blocked. This is the same filter the Web Bot Auth directory fetch uses.
  For local development against a receiver on your own machine, set
  `WEBHOOK_ALLOW_PRIVATE_ADDRESSES=true` with `APP_ENV=development`. The server refuses to start
  with it set while `APP_ENV` is `production`.

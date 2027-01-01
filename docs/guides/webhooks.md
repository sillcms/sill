# Outgoing webhooks

The CMS can POST a small JSON message to your own services whenever a public entry changes: a
search indexer, a newsletter tool, a chat notification. Administrators manage the endpoints under
**Integrations > Webhooks** or through the admin API. Every delivery is signed, retried and listed in
a log.

## Events

| Event | Sent when |
| --- | --- |
| `entry.published` | An entry becomes published, by an editor or by a scheduled publish |
| `entry.updated` | A published entry stays published and its title, body, SEO, slug, type or language changes |
| `entry.unpublished` | A published entry moves to draft, scheduled, private or trash |
| `entry.deleted` | A published entry is deleted |
| `webhook.test` | An administrator sends a test event. Endpoints don't subscribe to it |

Changes to entries that were never public send nothing, so drafts stay private.

## Who can do what

Adding, changing and testing endpoints and sending deliveries again need the `webhooks:manage`
capability, which only administrators have. Editors, through `integrations:read`, see the endpoints
and the delivery log, but not the signing secret, the part of an address after the host, the text of
an error, or the body of a receiver's answer.

An API token needs the `entries:read` and `entries:edit_any` scopes too, the same ones that show the
payload in the log, for two actions that send a stored payload to the address the endpoint has now:

- Send a delivery again.
- Change the address of an endpoint while deliveries are queued or waiting for it. Without the two
  scopes the API answers `403` and changes nothing. Test events don't count: they say nothing about an
  entry.

With `webhooks:manage` alone, a token can still add and delete endpoints, change everything else about
them, turn them off and on, and change the address when nothing is queued or waiting.

## Add an endpoint

In the admin, open **Integrations > Webhooks** and select **Add endpoint**. Sill makes the signing
secret and shows it once, so save it in the receiving service before you close the dialog.

With the API:

```sh
printf 'Authorization: Bearer %s\n' "$CMS_TOKEN" |
  curl -X POST https://cms.example.com/api/v1/admin/webhooks \
    -H @- -H "Content-Type: application/json" \
    -d '{"name":"Search index","url":"https://hooks.example.com/cms","events":["entry.published","entry.deleted"],"languages":["en"]}'
unset CMS_TOKEN
```

- `name` is optional, up to 100 characters.
- `url` must be an absolute `https://` URL without credentials, on a public address.
- `events` is any non-empty subset of the four entry events above.
- `languages` limits the endpoint to entries in these languages. Leave it out or empty for every
  language.
- `secret` is only for a secret you already have, 16 to 256 characters. Without it, the response
  carries the one Sill made.

No later response carries the secret. The database holds it encrypted with a key derived from
`SESSION_ENCRYPTION_KEY`.

`PUT /api/v1/admin/webhooks/:id` replaces the name, URL, events and languages. Deliveries that are
already queued or waiting go to the new URL, so a token needs [two more scopes](#who-can-do-what) to
change it while there are any. `DELETE` removes the endpoint and its delivery log, and
drops what was queued for it.

## Turn an endpoint off and on

While an endpoint is off, its events wait. When you turn it on, choose whether to send the waiting
events, oldest first, or to drop them. Dropping also stops the retries of earlier events, but not test
events. Dropped events stay in the log as **Not sent**. The limits of the delivery log apply to waiting
events too: one that the log deletes is not sent.

Sill turns an endpoint off by itself after 10 failed attempts in a row that span at least an hour.
The Webhooks page then shows **Off after failures**, and Integrations shows how many endpoints are
off. A successful delivery starts the count again; test events don't count.

## Change the signing secret

**Change the signing secret** (`POST /api/v1/admin/webhooks/:id/rotate-secret`) makes a new secret
and shows it once. For the next 24 hours:

- `X-CMS-Timestamp-Signature` and `X-CMS-Signature` are still made with the old secret, so the
  receiver keeps working.
- `X-CMS-Timestamp-Signature-Next` has the timestamp signature made with the new secret.

After that, the first two headers are made with the new secret and the third is gone. To change over
without a failed delivery, give the receiver the new secret within the 24 hours and let it accept a
request when either timestamp header matches a secret it knows.

If you change the secret again within the 24 hours, only the new secret is replaced. The old one signs
for another 24 hours.

If someone else may know the old secret, don't wait for the 24 hours. Change the secret, give the
receiver the new one, then select **Stop using the old secret**
(`DELETE /api/v1/admin/webhooks/:id/previous-secret`). From the next delivery on, only the new secret
signs. Deliveries that the receiver refuses in between are retried like any other.

After a change of `SESSION_ENCRYPTION_KEY`, Sill can't read the stored secrets and sends nothing.
Change the secret of each endpoint; the new one then signs at once, without the 24 hours.

## Send a test event

**Send a test event** (`POST /api/v1/admin/webhooks/:id/test`) sends one signed `webhook.test` request
and shows the answer. The body has only `event` and `timestamp`. A test is tried once and also goes to
an endpoint that is off.

At most 5 test events can wait for one endpoint. While 5 wait, the API answers `409` to another one and
the admin shows the reason. A test without a result, for example because the server stopped during the
attempt, ends as **Failed** within about 8 minutes and is not sent any more.

## The delivery log

The **Deliveries** tab (`GET /api/v1/admin/webhooks/deliveries`) lists each event per endpoint, newest
first, with its result, status code, duration and number of tries. Filter it by endpoint or result.

| Result | `status` | Meaning |
| --- | --- | --- |
| Queued or retrying | `pending` | Not sent yet, or it failed and will be tried again |
| Waiting | `waiting` | The endpoint is off |
| Delivered | `delivered` | The receiver answered 2xx |
| Failed | `failed` | The last attempt failed |
| Not sent | `dropped` | It waited, and was left out when the endpoint was turned on |

Once a delivery is **Delivered**, an older attempt that fails late only adds to the number of tries. The
status code, the duration and the answer stay those of the attempt that arrived.

Open a delivery to see the payload and the start of the receiver's answer. Sill keeps the first 4 KB
of the answer, with the signing secret replaced by `[secret]` when the receiver repeats it.
**Send again** sends a finished delivery once more with the same `X-CMS-Delivery` and body. The
endpoint must be on. When the delivery was dropped before a planned retry, sending it again replaces
that retry. A delivery whose last attempt has no result, for example because the server stopped
during it, ends as **Failed** once River gives up on it, about an hour later. You can then send it
again. The API answers `409`, and the admin shows the reason, in two more cases:

- An attempt of the same delivery is running. Try again when it is over.
- 20 deliveries that were sent again still wait for the endpoint, retries included. A test event that
  you send again counts toward the limit of 5 test events instead.

A job that runs every five minutes deletes deliveries older than 30 days and, for each endpoint, all
but the newest 5,000. Deliveries that are still queued stay, whatever their number, until they are 30
days old. A delivery that is deleted from the log is not sent any more.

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
the change was made.

Deliveries can arrive more than once and out of order: several are sent at the same time, and a failed
one is tried again later. `X-CMS-Delivery` is the same each time one delivery is sent, so a receiver can
skip a repeat. To skip an older change that arrives late, compare `timestamp` with the last one you
handled for the same `entry_id`.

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
- Deliveries that were sent again run on the `webhooks_manual` queue and test events on
  `webhooks_tests`, with 2 workers each. A slow receiver of those doesn't delay the events of other
  endpoints, and tests don't delay what is sent again or the log's cleanup.
- Any response other than 2xx, a timeout or a connection error is retried with River's backoff
  (attempt⁴ seconds plus jitter), up to 10 attempts over about five hours.
- An attempt that starts while the endpoint is off is held back as **Waiting** and does not count.
- One attempt may take at most 10 seconds. Redirects are not followed: a 3xx counts as a failure.
- The URL must resolve to a public address. Saving an endpoint whose host is a non-public IP
  address or `localhost` returns 422 on `url`. Loopback, private, link-local, CGNAT and other
  special-purpose ranges are also refused when the connection is made, so a DNS name that points
  inside your network is still blocked. This is the same filter the Web Bot Auth directory fetch uses.
  For local development against a receiver on your own machine, set
  `WEBHOOK_ALLOW_PRIVATE_ADDRESSES=true` with `APP_ENV=development`. The server refuses to start
  with it set while `APP_ENV` is `production`.

## Upgrade from a release without the delivery log

The first start of the new release encrypts the signing secrets that were stored as plain text.
Receivers notice nothing. A server of the older release cannot read them any more and signs with an
empty secret, so stop the old servers before you start the new one. If you go back to the older
release, register the endpoints again.

Database backups made before the upgrade still hold the secrets as plain text. If other people can
read those backups, change the secret of each endpoint after the upgrade.

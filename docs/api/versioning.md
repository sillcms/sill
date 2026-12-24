# API versioning

The CMS version is the path segment in `/api/v1` for the admin API and `/api/public/v1` for the public content API.

Additive changes happen inside the current version: new endpoints, new response fields, and new optional query parameters or headers. Removing or renaming a field, changing a field's type or meaning, or tightening validation requires the next versioned path, such as `/api/v2`. When a v2 API ships, the release notes announce it and v1 remains available for at least six months. Owner decision D31 makes the removed private build API `/api/v1/public` an exception to that overlap; [upgrading.md](upgrading.md) has the migration notes.

Error responses use RFC 9457 `application/problem+json`. The deprecated `error` member duplicates `detail` for one release so older clients can migrate; new clients read `detail`. Every response carries `X-Request-Id`, and problem responses repeat it as `request_id`.

Admin create endpoints accept `Idempotency-Key`. Reusing a key with the same request body within 24 hours replays the first stored response; reusing it with a different body returns 422. Keys are scoped to the authenticated user, method, and path, and only the credential that made the first request (the session, API token or app access) gets its stored response: the same key from another credential of that user answers 422. Keys used before the upgrade that introduced this answer 422 until their 24 hours are over; check whether the first request created the item before you send it with a new key.

An unfinished request holds its key for five minutes. After that lease expires, a retry with the same body may take the key over; the superseded request cannot overwrite the retry's stored response or release its hold.

When a create response carries a one-time secret, such as a plaintext API token or a signed upload URL, the response body is not stored. A retry with the same key returns 409 instead of revealing the secret again.

Rate-limited routes return `RateLimit-Limit`, `RateLimit-Remaining`, and `RateLimit-Reset`; a 429 response also carries `Retry-After`.

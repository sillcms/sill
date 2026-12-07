# API error model and versioning (#101, part)

The rest of #101 (one pagination shape, rate-limit headers, `Idempotency-Key`) comes later: idempotency needs a migration and paging changes the site's client.

## Build

1. **Problem details.** `errorHandler` in `api/internal/httpapi/httpapi.go` answers every error as RFC 9457 `application/problem+json`: `type` (`about:blank` unless a specific type below applies), `title` (the status text), `status`, `detail` (today's message; still never internal error text), and `instance` (the request path). Keep `type` `about:blank` (the CMS has no public problem-type pages yet) and add a `code` member naming the class: `validation`, `not_found`, `forbidden`, `conflict`, `unauthorized`, `too_large`, `internal`. Validation errors add `errors: [{"field": "...", "message": "..."}]` when the package's ValidationError names a field (add a `Field` to the ValidationError types only where the code already knows it; do not rework messages). Keep the 413 plain-text case only if a test needs it; otherwise make it problem JSON too.
2. Keep the existing `error` key alongside for one release, holding the same text as `detail`, so current clients keep working. Say so in the versioning policy.
3. **Request id.** Every API response carries `X-Request-Id` (taken from the request if it is a safe token of at most 64 characters, else a new UUID); problem responses include it as `request_id`, and the server log line for a 500 includes it.
4. **Versioning policy.** `docs/reference/api.md` gets a section: the version is the `/api/v1` path segment; additive changes (new fields, endpoints, optional parameters) happen within v1; removing or renaming a field, changing a type or meaning, or tightening validation needs v2, announced in release notes, with v1 kept for at least six months after v2 ships; deprecated fields are marked in the reference. Document the problem format there too.
5. Tests: table tests over each error class (`fiber.Error`, each ValidationError, not found, forbidden, conflict, unauthorized, unknown error) asserting status, content type, `type`, `detail`, `error` and that an unknown error's text never reaches the body.

The web client only reads the status code (`web/src/lib/cms.ts`), so no web change is needed; confirm that.

## Done when

Every API error is problem JSON with a request id, the policy is documented, and `scripts/check.sh` passes.

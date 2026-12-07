# Web Bot Auth and bot handling (#106)

Checks: `web-bot-auth` (`GET /.well-known/http-message-signatures-directory` returns JSON with at least one JWK carrying `kid` or `kty`) and `bot-ua-differential` (GPTBot and ClaudeBot get the same status and body as a browser).

The CMS signs its own outgoing requests, so the directory publishes the CMS's own key; verifying other bots' signatures is the second half.

## Build

1. **Signing key.** New package `api/internal/botauth`. `CMS_SIGNING_KEY` (new env var): a base64 Ed25519 seed. When unset, the key directory answers 404 and nothing signs; never generate a key silently. Key id: the RFC 7638 JWK thumbprint of the public key.
2. **Key directory.** The front door answers `GET`/`HEAD /.well-known/http-message-signatures-directory` itself (no renderer round trip, no database query) with `{"keys":[<public JWK: kty OKP, crv Ed25519, x, kid>]}`, `Content-Type: application/http-message-signatures-directory+json`, `Cache-Control: public, max-age=86400`. The private seed never appears in any response or log. Same answer in static mode.
3. **Signing outgoing requests.** The webhook publisher (`WebhookPublisher.Publish` in `api/internal/deploy/deploy.go`) keeps its `X-CMS-Signature` HMAC and also signs each request per RFC 9421 with the Web Bot Auth profile: `Signature-Agent` naming the site's directory URL (`SITE_URL` + the path), `Signature-Input` covering `@authority` and `signature-agent`, `created`, `expires` (created + 5 min), `keyid`, `alg="ed25519"`, `tag="web-bot-auth"`, and `Signature`. Only when the key is set. Unit tests verify a produced signature with the public key and fail on a changed header.
4. **Verifying incoming bots.** The front door verifies a request that carries `Signature`, `Signature-Input` and `Signature-Agent`: fetch the agent's directory over HTTPS only, refusing any host that resolves to a loopback, private, link-local or unspecified address (check the dialed IP in the dialer's Control hook, not just a pre-resolve, so DNS rebinding cannot reach internal services) and never following redirects (10 s timeout, cached in memory 1 hour, at most 1 MB, at most 100 directories), check the signature and the time window. A verified request is logged with the agent host; a bad signature is logged once per agent per hour. Verification never changes what is served, its status or its cache key, and a fetch failure never fails the visitor's request. Tests with a local test server as the agent directory.
5. **Same content for bots.** A test that GETs a page through the front door with a browser, `GPTBot` and `ClaudeBot` user agent and asserts the same status, body and cache behavior. The AI policy keeps living in `robots.txt`.
6. Docs: `CMS_SIGNING_KEY` in `docs/reference/configuration.md` and `.env.example` (how to make a seed: `openssl genpkey -algorithm ed25519 -outform DER | tail -c 32 | base64`), and a Web Bot Auth paragraph in `docs/guides/caching-and-publishing.md`.

No new dependency: `crypto/ed25519`, `crypto/sha256` and `encoding/base64` cover this. This touches the front door, so the owner merges it.

## Done when

The directory returns the public JWK with the key set and 404 without it, outgoing webhooks verify against it, incoming signatures verify in tests without changing responses, and `scripts/check.sh` passes.

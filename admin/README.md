# Admin app

The CMS admin: Vite, React, TypeScript, TanStack Router (file-based routes in `src/routes/`) and
TanStack Query. It talks to the Go API's `/api/v1/admin` routes on its own origin and signs people in
with the session cookie; API tokens stay for scripts and agents.

```sh
bun install
bun run dev        # http://localhost:5173, proxies /api to CMS_API_URL (default http://localhost:8795)
                   # and media files (/media/…) to the site front door at CMS_SITE_URL (default http://localhost:8080)
bun run typecheck
bun run build      # static files in dist/
```

## First login

People have no password until they use a reset link. Until the CMS can send mail, print one with the
CLI and hand it over:

```sh
cd api && go run ./cmd/sill user reset-link --admin-url http://localhost:5173 person@example.com
```

The link works once and expires after an hour. Setting a password ends the person's other sessions.
New passwords are hashed with argon2id; an existing bcrypt hash still verifies once and is replaced on
that successful login.

## Sessions

- `POST /api/v1/admin/session` with `{email, password}` sets an HttpOnly, SameSite=Lax `cms_session`
  cookie (Secure over https). Sessions last 24 hours and end after 2 hours without a request by default;
  administrators can change both lifetimes.
- `GET /api/v1/admin/session` returns the signed-in user; `DELETE` logs out.
- `GET /api/v1/admin/sessions` lists the person's live sessions with device, client IP and activity times;
  `DELETE /api/v1/admin/sessions/:id` revokes one and `DELETE /api/v1/admin/sessions` revokes every other one.
- `GET /api/v1/admin/login-history` lists successful and failed password sign-ins for the signed-in person.
- `GET/PUT /api/v1/admin/security/session-policy` reads or replaces `idle_timeout_seconds` (60-31536000)
  and `absolute_lifetime_seconds` (300-31536000); the idle timeout cannot exceed the absolute lifetime.
  `allow_keep_signed_in` says whether a sign-in may ask for longer; `GET /api/v1/admin/session/options` tells
  the sign-in page the same without a session.
- `GET/PUT /api/v1/admin/security/password-policy` reads or replaces `min_length` (8-128, default 12)
  and `breach_check`. When `breach_check` is true, a reset checks the password against Pwned Passwords
  with k-anonymity: only the first five characters of its SHA-1 lookup key leave the API. A listed
  password is refused, and the reset fails when the service cannot be checked.
- Session tokens rotate every 15 minutes. A two-minute grace period accepts the previous cookie for requests
  already in flight; the database stores only encrypted successor tokens.
- Every request that changes state with the cookie must send `X-CMS-CSRF: 1`; `src/api.ts` does this.
- Login allows 10 attempts per email and 20 per client address in 15 minutes. The counters live in
  the API process's memory.

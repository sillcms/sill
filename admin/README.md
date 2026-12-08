# Admin app

The CMS admin: Vite, React, TypeScript, TanStack Router (file-based routes in `src/routes/`) and
TanStack Query. It talks to the Go API's `/api/v1/admin` routes on its own origin and signs people in
with the session cookie; API tokens stay for scripts and agents.

```sh
bun install
bun run dev        # http://localhost:5173, proxies /api to CMS_API_URL (default http://localhost:8795)
bun run typecheck
bun run build      # static files in dist/
```

## First login

People have no password until they use a reset link. Until the CMS can send mail, print one with the
CLI and hand it over:

```sh
cd api && go run ./cmd/cms user reset-link --admin-url http://localhost:5173 person@example.com
```

The link works once and expires after an hour. Setting a password ends the person's other sessions.

## Sessions

- `POST /api/v1/admin/session` with `{email, password}` sets an HttpOnly, SameSite=Lax `cms_session`
  cookie (Secure over https). Sessions last 24 hours and end after 2 hours without a request.
- `GET /api/v1/admin/session` returns the signed-in user; `DELETE` logs out.
- Every request that changes state with the cookie must send `X-CMS-CSRF: 1`; `src/api.ts` does this.
- Login allows 10 attempts per email and 20 per client address in 15 minutes. The counters live in
  the API process's memory.

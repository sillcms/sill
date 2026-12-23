# Security: deep dive

Start every review from the trust boundaries. Where does untrusted data enter (admin and public HTTP requests, MCP tool calls, uploaded files, deploy hook responses, bot signatures)? Which sensitive operation can it reach (SQL, shell, file paths, outbound URLs, logs, responses, redirects)? Trace the value back to where it entered before you rate a finding, and note which validation already exists upstream.

## Contents

- [SQL and pgx](#sql-and-pgx)
- [Requests through Fiber](#requests-through-fiber)
- [Deadlines on every call](#deadlines-on-every-call)
- [Secrets and logs](#secrets-and-logs)
- [Random values and crypto](#random-values-and-crypto)
- [Processes, paths and outbound requests](#processes-paths-and-outbound-requests)
- [Dependencies and tooling](#dependencies-and-tooling)

## SQL and pgx

Injection happens when input becomes part of the statement PostgreSQL parses. With pgx, a `$n` placeholder sends the value in a separate protocol field, so it can only ever be data. Text you format into the query string is code:

```go
// Safe: the value is a parameter.
row := pool.QueryRow(ctx, `SELECT id FROM entries WHERE slug = $1 AND lang = $2`, slug, lang)

// SQL injection: the value is part of the SQL text.
row = pool.QueryRow(ctx, fmt.Sprintf(`SELECT id FROM entries WHERE slug = '%s'`, slug))
```

`AGENTS.md` sets the rule: SQL takes values only as `$n` parameters. Never build SQL from input with `fmt.Sprintf` or string concatenation; a dynamic identifier must come from a fixed allow-list.

- Constant SQL fragments joined in code are fine (`SELECT ` + cols + ` FROM entries`, where `cols` is a package constant). Input never is.
- Dynamic identifiers (sort column, direction) come from a map of fixed strings. Reject unknown keys.

```go
var entrySortColumns = map[string]string{
	"updated": "updated_at",
	"title":   "title",
}

func entryOrderBy(sort string, desc bool) (string, error) {
	col, ok := entrySortColumns[sort]
	if !ok {
		return "", ValidationError{Msg: "unknown sort field", Field: "sort"}
	}
	if desc {
		return col + " DESC", nil
	}
	return col + " ASC", nil
}
```

- `LIKE` patterns: pass the pattern as a parameter and escape `%`, `_` and `\` in the user's part, or a search for `%` matches everything.
- `ANY($1)` with a Go slice replaces a hand-built `IN (...)` list.
- Parse ids before use: `uuid.Parse(c.Params("id"))`. An invalid id is a 400 or 404, not a database error.

## Requests through Fiber

- **Where `c.IP()` comes from.** By default it is the TCP peer address. Fiber reads `X-Forwarded-For` only when the app config enables `TrustProxy` and lists the proxies in `TrustProxyConfig`; turning on `ProxyHeader` alone lets any caller choose its own address. The public API trusts forwarded addresses only from the proxies in `TRUSTED_PROXIES` (see `publicAPIClientIP` in `api/internal/sitecache`). Never use a client IP for authorization, rate limiting or audit records without that check.
- **Request size.** `MaxRequestBody` in `api/internal/httpapi/body.go` caps the request body on every route of the API app at 3 MiB, except the upload routes listed in `uploadRoutes`. Each of those takes its own limit (`MEDIA_MAX_MB` for media) and runs `receiveUpload` after its permission check, so a new upload route needs an entry there. The front door sets its own `BodyLimit` of 1 MiB. Code that reads an upload or a response from another server still wraps the reader in `io.LimitReader`.
- **What an error response contains.** Handlers return errors and `errorHandler` writes the body: a 5xx says `internal error` and the cause goes to the log, while a 4xx may carry the validation message. A bind or driver error is never copied into the response.
- **Ownership checks.** `auth.Require(cap)` answers "may this user edit entries at all". Whether they may edit *this* entry is a separate check, which stores receive as an `allowed` function (see `content.Store.write`). Without it, an author could change the id in the URL and edit someone else's draft.
- **Redirect targets.** A redirect target from input must start with `/` and not `//`, or be an absolute http(s) URL.
- **Diagnostics.** The front door app serves visitors only: `net/http/pprof` handlers and admin routes never go on it.

## Deadlines on every call

Each call that waits on something outside the process needs an upper bound. Otherwise one slow peer, or many deliberately slow ones, ties up goroutines, connections and memory until the server stops answering.

- Outbound HTTP: the package-level helpers (`http.Get`, `http.Post`) and `http.DefaultClient` never time out. Keep one `http.Client` with `Timeout` set per purpose and pass the ctx with `http.NewRequestWithContext`.
- Database: give slow queries a context deadline. `c.Context()` in Fiber is not cancelled when the client leaves, so it does not bound a query by itself.
- Background work: River jobs and static builds have their own timeouts (`STATIC_BUILD_TIMEOUT`).

## Secrets and logs

- Secrets reach the program only through the environment. The server reads them in `config.Load` into `logging.Secret` fields, which print as `[redacted]`; the `sill` CLI reads `DATABASE_URL` itself. Never put a secret in code, test data or a command-line flag, where it ends up in git history or `ps` output.
- Never commit `.env`, tokens or deploy hook URLs.
- Logs record what happened, not credentials or people. Leave out tokens, `Authorization` and `Cookie` headers, request and response bodies, and the `Config` struct. Identify things by id (entry id, deploy id); add an email, name or IP only when the log line is useless without it.
- A `logging.Secret` prints `[redacted]` through `slog`. Converting it with `string(s)` to use it is fine; logging that string is not.
- Production logs use the JSON handler, which escapes newlines and other control characters in values, so text from a request cannot start a fake log line.

## Random values and crypto

- Anything that must not be guessed (API tokens, signed-upload ids, nonces, keys) comes from `crypto/rand`; `rand.Text()` *(Go 1.24+)* gives a ready-made random string. `math/rand/v2` is fine for jitter and shuffling, never for secrets.
- When checking a token, signature or MAC, compare with `hmac.Equal` or `subtle.ConstantTimeCompare`. An ordinary comparison returns early at the first differing byte, and the timing tells an attacker how much they got right.
- Use the standard library and `golang.org/x/crypto` building blocks rather than your own: AES-GCM to encrypt, HMAC-SHA256 to sign, `ed25519` for bot signatures, bcrypt or argon2id for passwords. MD5 and SHA-1 are not used for anything security-related.
- `InsecureSkipVerify: true` in a `tls.Config` belongs only in tests.
- If a crypto call returns an error, stop and return it. Carrying on with a zero key or an unchecked signature turns a failure into an open door.

## Processes, paths and outbound requests

- **Running a program.** Pass the program and each argument separately to `exec.CommandContext`; a shell (`sh -c` plus a formatted string) would interpret quotes, `;` and `$()` in the input. An argument from input that begins with `-` can be taken as an option, so reject it or put it after `--`. `STATIC_BUILD_CMD` is operator configuration, not request input.
- **File names from input.** `filepath.Join` cleans `..` but does not keep the result inside the base directory. Open such files through an `*os.Root` from `os.OpenRoot(dir)` *(Go 1.24+)*, which refuses to leave `dir`, or reject the name unless `filepath.IsLocal` accepts it. This matters for local media storage and the static site directory.
- **Server-side request forgery.** If a request can choose the host the server connects to (bot key directories, media fetches, webhooks), an attacker can point it at internal services. Parse the URL and check the error, accept only `https`, and decide on the IP address the dialer actually connects to, since a hostname can resolve differently later. `botauth` refuses reserved ranges in its dialer for this reason. Set `CheckRedirect` so a redirect cannot leave the allowed set.
- **Untrusted streams.** Put a byte limit on anything you decompress or decode from outside (`io.LimitReader`). Uploaded images are checked for size before decoding.

## Dependencies and tooling

- `govulncheck ./...`, run in `api/`, lists known vulnerabilities in dependencies, filtered to the functions this module actually reaches. Run it after changing dependencies and before a release.
- `go vet -p 1 ./...` runs in `scripts/check.sh`. CI also runs golangci-lint v2.15.0 with `api/.golangci.yml` (the standard linters plus `errorlint`) on the lines a pull request changes, so an unchecked error fails the pull request even when `scripts/check.sh` passes. Run it locally in `api/` with `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run --new-from-merge-base=origin/main ./...`.
- Add dependencies deliberately. Prefer the standard library. `AGENTS.md` requires a one-line reason in your report for any new dependency. Commit `go.sum`.
- Pin developer tools to a version. Since Go 1.24 a `tool` line in `go.mod` (added with `go get -tool`) records the tool and its version with the module's other requirements, and `go tool <name>` runs it; `go install ...@latest` gives everyone a different version.

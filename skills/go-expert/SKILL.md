---
name: go-expert
description: >-
  The general Go skill for this repository. Load it whenever you write, change, review, debug, test or
  name Go code under `api/`. Signals: a `.go` file or `api/go.mod` in the diff, a goose migration, a
  River worker, or a question about Go idioms, gofmt, go vet, govulncheck or pprof. Topics: errors,
  interfaces, goroutines and context, tests, runtime pitfalls, security, and the stack used here:
  Fiber v3 handlers, pgx/v5 with hand-written SQL, goose migrations, River jobs, log/slog and
  `config.Load`. Do NOT use for benchmark-led optimization (go-performance), end-to-end triage of a
  reported bug (triaging-bugs), or Go version capability and modernization questions (modern-go).
---

# Go expert

Use this skill for all Go work in `api/`. `AGENTS.md` holds the repository rules. Where this skill restates one of them, it uses the same words. If the two ever disagree, `AGENTS.md` wins.

The module's `go` line in `api/go.mod` sets which language features and standard-library APIs you may use; `modern-go` explains how to read it and how to raise it.

**References in this skill.** Open the one that matches the code you are touching, and in a review open every one the diff reaches:

- [testing.md](references/testing.md): table tests, fakes, Fiber handler tests, database tests, fuzzing.
- [style-and-naming.md](references/style-and-naming.md): names, declarations, control flow, function signatures, comments.
- [safety.md](references/safety.md): nil interfaces, shared slices, conversions, time values, `defer`, pgx pitfalls.
- [security.md](references/security.md): SQL injection, client IPs, timeouts, secrets, randomness, SSRF.

**Skills to load with this one.**

| Skill | When |
| --- | --- |
| `modern-go` | A changed `go` or `toolchain` line in `api/go.mod`, or code that uses a feature newer than Go 1.22 |
| `go-performance` | Work whose goal is speed or memory: a benchmark, a profile, `sync.Pool`, PGO or GC settings |
| [writing-comments](../writing-comments/SKILL.md) | Any doc comment or `//` comment you add or edit |
| [triaging-bugs](../triaging-bugs/SKILL.md) | Fixing a reported bug |
| [reviewing-changes](../reviewing-changes/SKILL.md) | Reviewing a branch or pull request |

## Repository layout

The Go module is `gocms/api` in `api/`. Binaries live in `api/cmd/*` (`server`, `sill`; `cms` is its old name, kept for one release). Packages live in `api/internal/*`, one package per domain (`content`, `terms`, `menus`, `media`, `redirects`, `auth`) plus infrastructure (`db`, `config`, `logging`, `httpapi`, `sitecache`, `deploy`, `scheduler`, `storage`). There is no `pkg/` directory and no top-level source directory. Follow the existing layering: domain stores own their SQL, `httpapi` owns routes and the error mapping.

## Code style

The rules come from Effective Go, the Go Code Review Comments wiki and the upstream naming and code-style skills (see NOTICE.md). `scripts/check.sh` enforces formatting, so `gofmt -s` is not optional.

- Names are `MixedCaps` or `mixedCaps`, constants included. Initialisms stay in one case: `entryID`, `mediaURL`, `HTTPClient`.
- A receiver is a one- or two-letter abbreviation of its type, the same on every method (`s *Store`).
- A package name is short, lower case and says what it provides; callers read `content.Store`, so the type does not repeat `Content`. Names like `util`, `common` or `helpers` say nothing and are not used here.
- Accessors drop the `Get` prefix (`Slug()`), and boolean methods read as a yes/no question (`IsPublished()`).
- Return early for errors and special cases, so the main path stays at the left margin. An `if` block that ends in `return` needs no `else`.
- `ctx` comes first in a parameter list. When a function would take many related values, take a struct instead (`content.Input`).
- Comments follow [writing-comments](../writing-comments/SKILL.md).

## Error handling

- An error return is never ignored. The one accepted `_` is a call whose result cannot matter, such as a best-effort cleanup delete after the real error is already being returned; anything else gets a comment.
- Add context when you pass an error up, using `%w` so callers can still inspect it: `fmt.Errorf("load entry %s: %w", id, err)`. Error strings start lower case and have no final period, since they end up in the middle of other messages.
- **Handle each error once: log it or return it, never both.** Stores and services return errors. Handlers return them to Fiber. `errorHandler` in `api/internal/httpapi/problem.go` maps them and logs the cause of a 500 once.
- Test for a sentinel with `errors.Is` and for a type with `errors.As`, or `errors.AsType[T](err)` *(Go 1.26+)*. A plain `==` stops working as soon as someone wraps the error, and comparing `err.Error()` text breaks when the wording changes.
- Domain packages define sentinels callers branch on (`content.ErrNotFound`, `ErrConflict`, `ErrForbidden`). Build not-found and conflict sentinels with `db.NotFound(msg)` and `db.Conflict(msg)`: they keep their own message and identity (`errors.Is(err, terms.ErrNotFound)` still tells a term from an entry) and also match `db.ErrNotFound` or `db.ErrConflict`, which is all `mapError` checks. A custom conflict type unwraps to its package's `ErrConflict` (`Unwrap`, not `Is`), so the chain reaches `db.ErrConflict`.
- Each domain package keeps its own `ValidationError{Msg, Field}` with `Error()` returning `Msg` and `ValidationField()` returning `Field`. That method is what `mapError` matches (the `validationFailure` interface in `problem.go`), so a new package's validation error needs only the method, not a new case.
- Map database errors inside the store with the `db` helpers, never by comparing SQLSTATE strings: `pgx.ErrNoRows` to `ErrNotFound`, `db.IsUniqueViolation` to `ErrConflict`, `db.IsForeignKeyViolation` and `db.IsCheckViolation` to a `ValidationError`, and `db.Constraint(err)` when the constraint name picks the message, as `terms.mapErr` does.
- A new sentinel or error type that should reach the client needs a kind `mapError` knows: a `db.NotFound`/`db.Conflict` sentinel, a `ValidationField` method, or its own case. Otherwise it becomes a 500.
- Never send internal error text, SQL or stack traces to clients. Unknown errors become `internal error`; the cause goes to the log.

```go
// Wrong: logged here and again by errorHandler.
if err != nil {
	slog.ErrorContext(ctx, "load entry failed", "err", err)
	return err
}

// Right: return it with context; errorHandler logs it once.
e, err := s.Get(ctx, id)
if err != nil {
	return Entry{}, fmt.Errorf("load entry %s: %w", id, err)
}
```

## Interfaces

- Define interfaces where they are used, not where they are implemented.
- Keep them small: one to three methods.
- Accept interfaces, return concrete types. Constructors return `*Store`, not an interface. A factory that picks an implementation at runtime is the exception.
- Do not add an interface until a second implementation or a test double needs it.
- Avoid `any` where a concrete type or a generic works.

## Concurrency

- Never start a goroutine without knowing how it stops. Every goroutine needs an owner and an exit: context cancellation, a closed channel, or a `sync.WaitGroup` someone waits on.
- Cap the number of goroutines working at once when the input size is not fixed, for example with a buffered channel used as a semaphore or `errgroup.Group.SetLimit`.
- Start goroutines with `wg.Go(func() { ... })` *(Go 1.25+)*. If you use `wg.Add`, it must run in the parent before `go`; inside the goroutine, `Wait` can return before the counter goes up.
- Channels transfer ownership, mutexes protect state. Only the sender closes a channel. Every blocking `select` includes `<-ctx.Done()`.
- Never hold a mutex across I/O or a database call.
- Nothing recovers a panic that escapes a goroutine: the whole server stops. Neither Fiber app mounts the recover middleware, and it would cover only the request goroutine anyway.
- Background work that runs on a schedule or must survive a restart belongs in a River job (`deploy.Worker`, `scheduler`), not a bare goroutine.

## Context

- Pass `ctx context.Context` as the first argument of every function that does I/O. Never store it in a struct.
- In a handler, pass `c.Context()` to stores. It carries the request id that `logging` attaches.
- `c.Context()` in Fiber v3 is not cancelled when the client disconnects or the handler returns. Put a deadline on slow calls yourself with `context.WithTimeout`.
- **Never use `c` (`fiber.Ctx`) after the handler returns or from another goroutine.** Fiber pools and reuses it. The admin app and the front door set `Immutable: true` so strings read from `c` stay valid; a new `fiber.New` call needs the same reason before it drops it.
- `context.Background()` belongs in `main`, tests (`t.Context()` is better) and top-level loops. Use `context.WithoutCancel(ctx)` plus its own timeout for work that must outlive a cancelled parent.
- `defer cancel()` right after `context.WithTimeout` or `context.WithCancel`.
- Context values carry request-scoped metadata only (request id, trace), keyed by an unexported type. Never function inputs.

## This repository's stack

### Fiber v3 (HTTP)

- Handlers are `func(c fiber.Ctx) error`. Return errors and let `errorHandler` map them. Do not write error responses by hand.
- Thin handlers: parse, call the store, return. Business rules live in the domain package.
- Use the helpers in `api/internal/httpapi/handler.go` and `paging.go`, not hand-rolled copies:
  - `bindBody[T](c)` decodes the JSON body and returns the 400 "invalid JSON body" problem on failure; never echo the bind error. Name a local type for an inline body (`type roleInput struct{...}`).
  - `sendData(c, status, v)` answers `{"data": v}`. Use `c.JSON(fiber.Map{...})` only when the response carries keys besides `data`.
  - `uuidParam(c, "id")` reads a UUID route parameter (any name, e.g. `"rev"`) and returns 400 "invalid id" when it does not parse.
  - `listPage(c)` reads `limit` and `offset` for every admin list: default 50, clamped to 100, 400 on a non-integer or negative offset.
- Domain validation returns the package's `ValidationError{Msg, Field}`, which becomes a 422 problem response.
- Guard admin routes with `auth.Require(auth.Cap...)` on the route itself.
- Group routes in a `register<Area>Routes(pub, adm fiber.Router, d Deps)` function in the area's file; `httpapi.New` only builds the app and calls them. `TestRouteTableGolden` pins the route table: update `testdata/routes.golden` with `-update-routes` only when a route change is intended.
- Redirect targets from input must start with `/` and not `//`, or be an absolute http(s) URL.
- Protect the visitor hot path. A change that adds a database query to a front-door or public route, including a first-request-only query, needs an explicit reason in your report. Prefer an existing query, a batch, or an in-memory cache refreshed by the purge listener.

```go
adm.Put("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
	id, err := uuidParam(c, "id")
	if err != nil {
		return err
	}
	in, err := bindBody[redirects.Input](c)
	if err != nil {
		return err
	}
	r, err := d.Redirects.Update(c.Context(), id, in)
	if err != nil {
		return err
	}
	return sendData(c, fiber.StatusOK, r)
})

adm.Get("/redirects", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
	limit, offset, err := listPage(c)
	if err != nil {
		return err
	}
	list, err := d.Redirects.ListPage(c.Context(), limit, offset)
	if err != nil {
		return err
	}
	return sendData(c, fiber.StatusOK, list)
})
```

### pgx/v5 and SQL

- Stores hold a `*pgxpool.Pool` and never hand it to handlers.
- SQL takes values only as `$n` parameters. Never build SQL from input with `fmt.Sprintf` or string concatenation; a dynamic identifier must come from a fixed allow-list. See [security.md](references/security.md).
- Queries on content tables (`entries`, `terms`, `menus`) filter by language unless they deliberately span a translation group.
- Multi-statement writes run inside `db.InTx(ctx, s.pool, func(tx pgx.Tx) (T, error) {...})` when they return a value, or `pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {...})` when they do not. Both commit when the function returns nil and roll back on any error, the commit's included; never write `Begin`, a deferred `Rollback` and `Commit` by hand. Inside, use `tx`, not the pool. Work that must follow the commit (deleting a storage object) goes after the call returns, as `media.Store.Delete` does.
- Every write that can change the public site must call the deploy notifier inside its transaction (see `content.Store.write`). The notifier type is `deploy.PublicChangeNotifier`, declared once; do not declare a local copy. A store's constructor passes it through `deploy.RequireNotifier`, which panics on nil at startup, so the store calls it without a nil check. Tests pass a recording notifier or `deploy.NotifierFunc(deploy.RecordTagsTx)`, never nil.
- Close `rows` and check `rows.Err()`, or use `pgx.CollectRows`.
- `Exec` on an `UPDATE` or `DELETE` that matched no row returns no error. When the row must exist, read `tag.RowsAffected()` and return `ErrNotFound` on zero.
- Enforce uniqueness with a unique index and map it with `db.IsUniqueViolation`, not with a select before the insert.

### goose migrations

- New migrations are new files in `api/internal/db/migrations/` with the number you were given. Never edit `00001_init.sql`.
- Migrations are forward-only and must be able to rerun after a partial failure: `IF NOT EXISTS`, `ON CONFLICT DO NOTHING`.
- Every foreign key column gets an index.

### River (jobs)

- A worker embeds `river.WorkerDefaults[Args]` and implements `Work(ctx, *river.Job[Args]) error`.
- Return an error to retry. Jobs can run more than once, so `Work` must be idempotent.
- Enqueue inside the same transaction as the write that needs the job, so a rollback drops the job too.

### log/slog (logging)

- Use `log/slog` with key-value pairs and the context: `slog.InfoContext(ctx, "deploy succeeded", "event", "deploy.succeeded", "deploy_id", id)`. The context variant adds trace and span ids. `logging.FromContext(ctx)` adds the request id.
- The message names the event and never changes; everything that varies (ids, counts, slugs, languages) goes in attributes, so log search can group on the message. Add a dotted `event` attribute.
- Attach errors as `"err", err`.
- Wrap secrets in `logging.Secret`. Its `LogValue` prints `[redacted]`. `config.Config` already does this for tokens, keys and the database URL.
- Never log tokens, passwords, cookies, full request bodies or personal data.

```go
slog.InfoContext(ctx, "deploy succeeded", "event", "deploy.succeeded", "deploy_id", deployID)

// Wrong: values are baked into the message, so no two lines group together.
slog.Info(fmt.Sprintf("published %d entries for %s", n, lang))
```

### Configuration

- `config.Load()` in `api/internal/config` reads the environment once at startup. Each `main` first loads `.env` with `godotenv`. `Load` returns `(Config, error)` and `main` exits on the error.
- Add a new server setting as a `Config` field read in `Load`, with its default there and its documentation in README and `.env.example`. The exceptions read the environment themselves: the `sill` CLI (`DATABASE_URL`), the OpenTelemetry settings in `internal/logging`, and `TEST_DATABASE_URL` in `internal/testdb`; don't add more without a reason.
- Hand constructors the fields they need. `Config` holds secrets, so it is never logged or put in a response as a whole.

### Tests

- Plain `testing`, with no assertion or mock library. Table tests with `t.Run` and `got`/`want` messages.
- Tests that need the database call `testdb.Open(t)`, which skips cleanly when `TEST_DATABASE_URL` is unset.
- `go test -p 1`, `go vet -p 1`. Never run parallel builds.
- A bug fix comes with a test that fails without the fix, when the failure is deterministic.
- A test must be able to fail on a real regression. Never change a test only to make it pass.
- Details: [testing.md](references/testing.md).

## Red flags

| Seen in a diff | Do instead |
| --- | --- |
| A symbol or syntax newer than the `go` line | Use what the line allows; raise the line in its own change (`modern-go`) |
| `result, _ := f()` on a call that can fail | Check it, or write why the error cannot matter |
| `fmt.Errorf("...: %v", err)` | `%w`, so `errors.Is` still finds the cause |
| `err == ErrX`, or matching on `err.Error()` | `errors.Is`, `errors.As`, `errors.AsType` |
| `panic` for a condition a caller can hit | Return an error; keep `panic` for broken invariants and `Must*` setup |
| `log.Fatal` or `os.Exit` outside `main` | Return the error; both skip deferred calls |
| `go func() { ... }()` with no way to stop it | Tie it to a ctx, a closed channel or a `WaitGroup` that someone waits on |
| One goroutine per item of an input of unknown size | A semaphore or `errgroup` with `SetLimit` |
| `wg.Add(1)` inside the goroutine | `wg.Go`, or `Add` before `go` |
| `fiber.Ctx` used after the handler returns or in a goroutine | Copy the values you need first |
| `context.Background()` or `context.TODO()` in code reached from a handler | Thread the handler's ctx through |
| The same error logged and then returned | Return it; `errorHandler` logs a 500 cause once |
| `err.Error()` in a 5xx response, or a handler that writes its own error JSON | Return the error to `errorHandler` |
| New sentinel error with no case in `mapError` | Build it with `db.NotFound`/`db.Conflict`, or add the case, or it becomes a 500 |
| `pool.Begin`, `defer tx.Rollback`, `tx.Commit` written by hand | `db.InTx` or `pgx.BeginFunc` |
| `pgErr.Code == "23505"` or another SQLSTATE literal | `db.IsUniqueViolation`, `db.IsForeignKeyViolation`, `db.IsCheckViolation`, `db.SQLState` |
| A package declaring its own `PublicChangeNotifier`, or `if s.notify != nil` | `deploy.PublicChangeNotifier` through `deploy.RequireNotifier`; call it unconditionally |
| `fmt.Sprintf` or `+` building SQL from input | `$n` parameters; allow-list identifiers |
| Content query without a language filter | Filter by `lang`, unless it spans a translation group on purpose |
| Public-site write without the deploy notifier in the transaction | Call it inside the transaction |
| Edit to `00001_init.sql`, or a migration that cannot rerun | New numbered file; `IF NOT EXISTS` |
| Foreign key column without an index | Add the index in the same migration |
| List endpoint without a `limit` clamp | Default 50, max 100 |
| New query on a front-door or public route | Give the reason in your report, or use a cache |
| `http.Get`, `http.Post` or `http.DefaultClient` | Those have no timeout; use a shared `http.Client` with `Timeout` and build requests with `http.NewRequestWithContext` |
| `os.Getenv` outside `config` | Add a `Config` field |
| Secret stored as `string` in config or logs | `logging.Secret` |
| Unstructured log message, or `fmt.Sprintf` in the message | `slog` key-value attributes |
| `t.Fatal`/`t.FailNow` called from a goroutine the test started | Report the error back to the test goroutine and fail there |
| Database test that fails instead of skipping without `TEST_DATABASE_URL` | Use `testdb.Open(t)` |
| `tls.Config.CurvePreferences` set, or `GODEBUG=tlsmlkem=0` or `tlssecpmlkem=0` | Leave both unset; the default offers the hybrid post-quantum key exchanges (Go 1.24+, more in 1.26) |
| New RSA, ECDH or ECDSA encryption to a public key, JWT signing, or a custom key combiner | Stop and ask for a security review before building it |

## Quality checklist

Run through this before you report the work as done:

- [ ] Nothing newer than the `go` line in `api/go.mod` is used.
- [ ] No error is dropped; each one is wrapped with `%w` and either returned or logged, not both.
- [ ] Clients see only mapped errors: no internal text, SQL or stack traces.
- [ ] Interfaces sit with their consumers; constructors return concrete types.
- [ ] Each goroutine has a known exit, and concurrency over variable input is capped.
- [ ] I/O functions take `ctx` first; `fiber.Ctx` is not kept past the handler.
- [ ] SQL uses `$n` parameters only; content queries filter by language.
- [ ] Public-site writes call the deploy notifier inside their transaction.
- [ ] Every outbound HTTP call has a deadline.
- [ ] Settings come from `config.Load`; secrets use `logging.Secret`.
- [ ] Log messages are fixed strings with values in attributes, and nothing secret or personal is logged.
- [ ] Tests use plain `testing`; database tests skip without `TEST_DATABASE_URL`.
- [ ] `scripts/check.sh` passes (`gofmt -s`, `go vet -p 1`, `go test -p 1`).

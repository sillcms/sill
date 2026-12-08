# Testing: deep dive

Tests in this repository use the standard `testing` package only. There is no assertion or mock library. `scripts/check.sh` runs `go test -p 1 -count=1 ./...` against a real PostgreSQL database.

## Contents

- [Files and names](#files-and-names)
- [Table-driven tests](#table-driven-tests)
- [Assertions with the standard library](#assertions-with-the-standard-library)
- [Fakes instead of mocks](#fakes-instead-of-mocks)
- [Testing Fiber handlers](#testing-fiber-handlers)
- [Database tests](#database-tests)
- [Concurrency, time and leaks](#concurrency-time-and-leaks)
- [Benchmarks and fuzzing](#benchmarks-and-fuzzing)
- [Commands](#commands)

## Files and names

- Test files sit next to the code they test. A large file may have several (`content_test.go`, `content_authz_test.go`, `content_validate_test.go`), grouped by behavior, never named after a single function.
- Top-level tests are named after what they cover: `TestParseLimit`, or `TestStore_Create` for a method. A subtest name is a few lower-case words describing the case (`"missing slug"`); you will type it after `-run` and read it in CI logs.
- A test file in `package content` can reach unexported names. Use `package content_test` when the point is to exercise only the exported API, as another package would.
- `go test -run TestName` must pass for every test on its own. No test relies on running after another or on data another test left behind.
- Check what a caller or user can see: return values, rows in the database, the HTTP status and body. Private fields and call counts change with every refactor.
- A test must be able to fail on a real regression. No constants asserted back at themselves, no fakes returning the value under test.

## Table-driven tests

Put the cases in a slice of structs, give each one a `name`, and run them all through one `t.Run` body that compares `got` with `want`:

```go
func TestParseLimit(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    int
		wantErr bool
	}{
		{name: "empty uses default", input: "", want: 50},
		{name: "within range", input: "20", want: 20},
		{name: "above max is clamped", input: "500", want: 100},
		{name: "not a number is rejected", input: "abc", wantErr: true},
		{name: "zero is rejected", input: "0", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseLimit(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseLimit(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("parseLimit(%q) = %d, want %d", tt.input, got, tt.want)
			}
		})
	}
}
```

- Failure messages name the call, what it returned and what was expected: `Func(input) = got, want want`.
- Use `t.Fatalf` when later lines cannot run (a nil result, a failed request). Use `t.Errorf` to report and continue.
- Call `t.Helper()` first thing in a helper that checks results, so a failure is reported at the line in the test that called it. Register teardown with `t.Cleanup` inside the helper, next to the setup it undoes.
- Do not call `t.Parallel()` in tests that use the database. They share one database and `testdb.Reset` truncates its tables. `t.Setenv` also forbids `t.Parallel()`.

## Assertions with the standard library

| Need | Use |
| --- | --- |
| Error matches a sentinel | `if !errors.Is(err, content.ErrNotFound) { t.Fatalf(...) }`. Stores wrap errors, so comparing with `==` misses them. |
| Error has a type | `var verr content.ValidationError; if !errors.As(err, &verr) { ... }`, then check `verr.Field` |
| No error before using the result | `if err != nil { t.Fatalf("...: %v", err) }` |
| Struct or slice equality | `reflect.DeepEqual(got, want)`; print both with `%+v` |
| Order-insensitive slices | Sort both with `slices.Sort` or `slices.SortFunc`, then compare |
| JSON equality | Decode both and compare values, not strings. pgx returns `jsonb` with normalized spacing. |
| Times | `got.Equal(want)`, or check `got.Sub(want).Abs() < time.Second`. Never `==`. |
| Response body has no internal detail | `if strings.Contains(string(raw), "sqlstate") { t.Fatal(...) }` |

## Fakes instead of mocks

Write a small fake for the interface the code consumes. Keep it in the test file.

```go
type fakePublisher struct {
	mu   sync.Mutex
	tags [][]string
}

func (f *fakePublisher) Publish(_ context.Context, tags []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tags = append(f.tags, slices.Clone(tags))
	return nil
}
```

- A fake records calls. The test asserts on what it recorded.
- Prefer the real dependency when it is cheap. A store test runs against PostgreSQL, not a fake pool. Fakes cannot catch wrong SQL, constraints or transaction behavior.
- Never fake `*pgxpool.Pool` or `fiber.Ctx`.

## Testing Fiber handlers

Build a Fiber app with the real `errorHandler` and middleware, register the route, and call `app.Test`. `api/internal/httpapi/problem_test.go` is the model:

```go
func TestCreateRedirect_InvalidBody(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
	app.Use(requestIDMiddleware)
	app.Post("/redirects", func(c fiber.Ctx) error {
		_, err := bindBody[redirects.Input](c)
		return err
	})

	req := httptest.NewRequest(http.MethodPost, "/redirects", strings.NewReader(`{`))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusBadRequest)
	}
	if got := resp.Header.Get(fiber.HeaderContentType); got != "application/problem+json" {
		t.Errorf("content type = %q, want application/problem+json", got)
	}
}
```

- To test a whole route group, build the app with `httpapi.New(deps)` and a database-backed `Deps`, as `httpapi_test.go` does.
- Test the error paths of `errorHandler` too: a malformed body is 400, a `ValidationError` is 422, each sentinel gets its own status, and any other error is a 500 whose body is `internal error`, with none of the cause in it.
- Check auth: a request without the capability gets 403 or 401, not the data.

## Database tests

- Call `testdb.Open(t)`. It opens `TEST_DATABASE_URL`, runs the CMS and River migrations, truncates mutable tables and closes the pool when the test ends. It skips the test when `TEST_DATABASE_URL` is unset, so `go test ./...` passes on a machine without PostgreSQL.
- Create fixtures with helpers such as `testdb.User(t, pool, role)` instead of copying `INSERT` statements.
- `scripts/check.sh` gives each checkout its own database, so parallel worktrees cannot truncate each other's tables.
- There is no `integration` build tag. Database tests run in the normal suite.
- A test for a new public-site write should check that a deploy was queued, since every such write must call the deploy notifier.

## Concurrency, time and leaks

- Run the race detector on packages that start goroutines: `go test -race -p 1 ./internal/<pkg>`. It is not part of `scripts/check.sh`, so run it yourself when your change adds concurrency.
- `t.Fatal`, `t.FailNow` and `t.SkipNow` must run on the test's own goroutine; called from another one, they stop only that goroutine. Collect errors from workers (a channel, or `errgroup.Wait`) and fail in the test body.
- Code that depends on the current time takes a clock (`now func() time.Time`) so the test can set it, instead of calling `time.Now()` itself.
- For code built on timers, `time.Sleep` or deadlines, use `testing/synctest` *(Go 1.25+)*. Inside `synctest.Test(t, func(t *testing.T) { ... })` the goroutines get a fake clock that jumps forward whenever all of them are blocked, so waits take no real time and the result is the same on every run; `synctest.Wait()` blocks until the other goroutines are idle.
- `t.Context()` *(Go 1.24+)* gives each test a context that is cancelled just before its `t.Cleanup` functions run. A cleanup that still talks to the database needs `context.WithoutCancel(t.Context())` or `context.Background()`.

## Benchmarks and fuzzing

- Write the benchmark loop as `for b.Loop() { ... }` *(Go 1.24+)*: only the body is timed, and the compiler cannot optimise its calls away. Add a `b.Run` per input size and compare results with `benchstat`; details are in `go-performance`.
- Code that takes input from outside (slugs, paths, redirect targets, file headers in uploads) gets a fuzz test. Seed it with known cases and assert properties that must hold for any input:

```go
func FuzzNormalizePath(f *testing.F) {
	f.Add("/about")
	f.Add("//evil.example")
	f.Fuzz(func(t *testing.T, s string) {
		got, err := normalizePath(s)
		if err == nil && strings.HasPrefix(got, "//") {
			t.Fatalf("normalizePath(%q) = %q, want no protocol-relative result", s, got)
		}
	})
}
```

## Commands

Run from `api/`. Never run parallel builds.

```bash
go test -p 1 -count=1 ./...                         # full suite, no cache
go test -p 1 -run 'TestErrorHandlerProblemDetails/not_found' ./internal/httpapi   # one subtest
go test -race -p 1 ./internal/deploy                # race detector on one package
go test -p 1 -cover -coverprofile=cover.out ./internal/content && go tool cover -html=cover.out
go test -p 1 -bench=. -benchmem ./internal/sitecache
go test -fuzz=FuzzXxx ./internal/<pkg>                 # one fuzz target
```

`scripts/check.sh` from the repository root is the gate. Run it before you say you are done.

---
name: modern-go
description: >-
  Load when the question is which Go release `api/` targets and what that allows: the `go` line in
  `api/go.mod` (`go 1.26.0`, toolchain go1.26.11), writing the newest idiom that line permits,
  swapping older patterns for current ones (sort.Slice, interface{}, loop-variable copies,
  wg.Add/Done, errors.As with a target variable, pointer helper functions), running `go fix` and its
  modernizers, generics, and what shifts when the `go` or `toolchain` line moves (GODEBUG defaults,
  loop variables, timers, GOMAXPROCS, encoding/json v2). Signals: a change to the `go`, `toolchain`,
  `godebug` or `tool` lines of go.mod, a "requires go1.N or later" error, a stdversion vet report,
  GOTOOLCHAIN or GOEXPERIMENT, a GODEBUG setting that no longer exists, or a request to modernize code
  or move to a newer Go. Do NOT use for general Go rules or goroutine design (go-expert), optimization
  (go-performance), or dependency minimum-version decisions.
---

# Modern Go in go-cms

`go-expert` holds the general Go rules for this repository. This skill answers one narrower
question: given the Go release `api/` targets, what is the current way to write this code, and
what changes when that target moves.

## Where the version is set

| Place | Value today | What it decides |
|---|---|---|
| `api/go.mod` `go` line | `go 1.26.0` | Language features and standard-library symbols you may use, and the default GODEBUG behaviour |
| `api/go.mod` `toolchain` line | `go1.26.11` | The toolchain `go` downloads and runs when the local one is older (`GOTOOLCHAIN=auto`) |
| `api/Dockerfile` build stage | the official `golang` image, tag `1.26.11-alpine` | The compiler that builds the shipped binary |
| `.github/workflows/check.yml` | `go-version-file: api/go.mod` | CI follows go.mod, so it needs no separate edit |

There is no `godebug` block in go.mod and no `//go:debug` directive, so
`go list -f '{{.DefaultGODEBUG}}' ./cmd/server` prints nothing: the binary runs with the defaults
of Go 1.26.

The `go` line is the ceiling for code. A symbol from a newer release fails to build with
"requires go1.N or later", and `go vet` reports it through the `stdversion` analyzer. Raise the
line on purpose (see [upgrading.md](references/upgrading.md)), never as a side effect of using one
new function.

## How to work

1. Read the `go` line before you write code. Everything in the table below up to Go 1.26 is
   available; Go 1.27 is not until the line moves.
2. Modernize the code your task touches. A sweep across unrelated packages is a separate change
   with its own pull request, because mixed into a feature it hides the feature.
3. Let the tool do the mechanical part: `go fix -diff ./...` from `api/` shows what the Go 1.26
   modernizers would change, `go fix ./...` applies it. Read the diff before you keep it.
4. Run `scripts/check.sh` afterwards. A modernization that changes behaviour is a bug, not a cleanup.

## What the `go 1.26` line gives you

Each row names the release that introduced the feature. All of them are usable in `api/` today.

| Area | Write | Instead of | Since |
|---|---|---|---|
| Types | `any` | `interface{}` | 1.18 |
| Numbers | `min(a, b)`, `max(a, b)`, `clear(m)` | `if` chains, delete loops | 1.21 |
| Collections | `slices.Contains`, `slices.Index`, `slices.SortFunc`, `slices.Sorted(maps.Keys(m))` | hand-written loops, `sort.Slice` | 1.21, 1.23 |
| Defaults | `cmp.Or(os.Getenv("X"), "fallback")` | `if v == "" { v = ... }` | 1.22 |
| Lazy setup | `sync.OnceValue`, `sync.OnceValues` | `sync.Once` plus package variables | 1.21 |
| Context | `context.WithoutCancel`, `context.AfterFunc`, `context.WithTimeoutCause` | goroutines that watch `Done()` | 1.21 |
| Loops | `for i := range n`; drop `v := v` copies | `for i := 0; i < n; i++` | 1.22 |
| Strings | `strings.Cut`, `strings.CutPrefix`, `strings.SplitSeq`, `strings.FieldsSeq`, `strings.Lines` | `Index` arithmetic, `Split` just to loop | 1.18, 1.20, 1.24 |
| Iterators | functions returning `iter.Seq[T]`, `slices.Collect` | callbacks or building a slice to range over | 1.23 |
| Random tokens | `crypto/rand.Text()` | encoding random bytes by hand | 1.24 |
| JSON | `json:",omitzero"` for `time.Time` and structs | `omitempty`, which never omits them | 1.24 |
| Files | `os.Root` / `os.OpenInRoot` for paths built from input | `filepath.Join` plus prefix checks | 1.24 |
| Tests | `t.Context()`, `for b.Loop()` | `context.Background()`, `for i := 0; i < b.N; i++` | 1.24 |
| Tools | `tool` lines in go.mod, `go tool <name>` | a `tools.go` file with blank imports | 1.24 |
| Goroutines | `wg.Go(func() { ... })` | `wg.Add(1)` + `go` + `defer wg.Done()` | 1.25 |
| Concurrency tests | `testing/synctest.Test` with a fake clock | `time.Sleep` in tests | 1.25 |
| Errors | `errors.AsType[*pgconn.PgError](err)` | `var target T; errors.As(err, &target)` | 1.26 |
| Pointers | `new("/" + slug + "/")`, `new(30)` | `func ptr[T any](v T) *T` helpers | 1.26 |
| Logging | `slog.NewMultiHandler` | a hand-written fan-out handler | 1.26 |

Two limits worth knowing:

- `errors.AsType[E]` requires `E` to implement `error`. `content.mapErr` matches PostgreSQL
  errors through `interface{ SQLState() string }`, which has no `Error` method, so that call
  stays on `errors.As` unless it switches to the concrete `*pgconn.PgError`.
- `wg.Go` is for work that cannot fail and must not panic. When the goroutines return errors or
  should stop on the first failure, `errgroup` is still the tool.

## Example: a header parser in `sitecache`

`parseTags` in `api/internal/sitecache/frontdoor.go` splits a header value only to loop over
the parts. On Go 1.24 or later the loop can range over an iterator, so no `[]string` is built.
`isHTML` slices `strings.Split(...)[0]` to take the text before `;`, which `strings.Cut` does
directly.

```go
func parseTags(value string) []string {
	var tags []string
	for tag := range strings.SplitSeq(value, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

func isHTML(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType, _, _ = strings.Cut(contentType, ";")
		mediaType = strings.TrimSpace(mediaType)
	}
	return strings.EqualFold(mediaType, "text/html")
}
```

Both keep their results: `SplitSeq` yields the same pieces as `Split`, including empty ones, and
`Cut` returns the whole string when there is no `;`. Change code like this when your task is in
that file anyway; on its own it is a cleanup pull request, not part of a feature.

## Deprecated APIs and their replacements

| Old | Use | Since |
|---|---|---|
| `math/rand` | `math/rand/v2`; delete `rand.Seed` calls | 1.22 |
| `reflect.PtrTo` | `reflect.PointerTo` | 1.22 |
| `reflect.SliceHeader`, `reflect.StringHeader` | `unsafe.Slice`, `unsafe.String` | 1.21 |
| `runtime.SetFinalizer` | `runtime.AddCleanup` | 1.24 |
| `golang.org/x/crypto/sha3`, `hkdf`, `pbkdf2` | `crypto/sha3`, `crypto/hkdf`, `crypto/pbkdf2` | 1.24 |
| `cipher.NewOFB`, `cipher.NewCFBEncrypter` | an AEAD such as AES-GCM | 1.24 |
| `testing/synctest.Run` | `testing/synctest.Test` | 1.25 |
| `go.uber.org/automaxprocs` | nothing: `GOMAXPROCS` follows the container CPU limit | 1.25 |
| `httputil.ReverseProxy.Director` | `ReverseProxy.Rewrite` | 1.26 |
| `rsa.EncryptPKCS1v15` for new code | `rsa.EncryptOAEP` or `crypto/hpke` | 1.26 |
| `go tool doc` | `go doc` | 1.26 |

## Order of work when modernizing

Fix what can be wrong before what is only old:

1. Correctness and safety: `math/rand` used for tokens or ids, paths from input opened without
   `os.Root`, `==` on wrapped errors, deprecated crypto, `govulncheck` findings.
2. Readability: `any`, `min`/`max`, `range n`, dropping `v := v` copies, the `slices`, `maps` and `cmp` helpers,
   `sync.OnceValue`, `wg.Go`, `t.Context()`, `b.Loop()`, `errors.AsType`, `new(expr)`.
3. When convenient: iterators, `SplitSeq`, `tool` lines, generic helpers.

## Go 1.27 is not available yet

Go 1.27 was released in August 2026; `api/` still targets 1.26. Do not write code that needs it
until the `go` line moves. Before that move, read <https://go.dev/doc/go1.27>, in particular the
GODEBUG settings it removes and the switch of `encoding/json` to the v2 implementation, and
follow [upgrading.md](references/upgrading.md). Release notes for every version are at
<https://go.dev/doc/devel/release>.

## Commands

Run from `api/`:

```bash
go list -m -f '{{.GoVersion}}'                  # the go line
go list -f '{{.DefaultGODEBUG}}' ./cmd/server   # GODEBUG values that differ from the toolchain default
go fix -diff ./...                              # what the modernizers would change
go fix ./...                                    # apply them
go tool fix help                                # the modernizers this toolchain ships
go vet -p 1 ./...                               # includes stdversion
```

## References

- [references/modernize.md](references/modernize.md): `go fix` analyzers, before/after examples
  for each feature in the table, JSON and generics guidance.
- [references/upgrading.md](references/upgrading.md): moving the `go` and `toolchain` lines,
  GODEBUG, dependencies, verification and rollout.
- Go release notes: <https://go.dev/doc/devel/release>.

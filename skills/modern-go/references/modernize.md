# Modernizing code in `api/`

How to bring existing Go code up to the idioms the `go 1.26.0` line allows, with the tool first
and by hand where the tool stops. The version table lives in [SKILL.md](../SKILL.md).

## Contents

- [Using `go fix`](#using-go-fix)
- [Changing code by hand](#changing-code-by-hand)
- [Errors](#errors)
- [Pointers to values](#pointers-to-values)
- [Goroutines](#goroutines)
- [Defaults with `cmp.Or`](#defaults-with-cmpor)
- [Collections and iterators](#collections-and-iterators)
- [Files from input](#files-from-input)
- [Tests and benchmarks](#tests-and-benchmarks)
- [JSON](#json)
- [UUIDs](#uuids)
- [Generics](#generics)

## Using `go fix`

Since Go 1.26, `go fix` runs a set of modernize analyzers and applies their suggested edits.
`go tool fix help` lists the ones your toolchain has; on go1.26.11 they are:

| Analyzer | Rewrites |
|---|---|
| `any` | `interface{}` to `any` |
| `fmtappendf` | `[]byte(fmt.Sprintf(...))` to `fmt.Appendf(nil, ...)` |
| `forvar` | removes `v := v` inside loops |
| `mapsloop` | copy loops over maps to `maps.Copy`, `maps.Collect` and friends |
| `minmax` | `if`/`else` choosing a bound to `min` or `max` |
| `newexpr` | `func p(v T) *T { return &v }` helpers to `new(v)`, marked `//go:fix inline` |
| `inline` | calls to functions marked `//go:fix inline` are replaced by their body |
| `omitzero` | `omitempty` on struct-typed fields to `omitzero` |
| `rangeint` | `for i := 0; i < n; i++` to `for i := range n` |
| `reflecttypefor` | `reflect.TypeOf(x)` to `reflect.TypeFor[T]()` |
| `slicescontains` | search loops to `slices.Contains` / `slices.ContainsFunc` |
| `slicessort` | `sort.Slice` on basic types to `slices.Sort` |
| `stditerators` | `Len`/`At` loops to the iterator methods |
| `stringsbuilder` | `+=` in a loop to `strings.Builder` |
| `stringscut`, `stringscutprefix` | `Index` arithmetic and `HasPrefix`+`TrimPrefix` to `Cut` and `CutPrefix` |
| `stringsseq` | `range strings.Split(...)` to `range strings.SplitSeq(...)` |
| `testingcontext` | `context.WithCancel` in tests to `t.Context()` |
| `waitgroup` | `wg.Add(1)` + `go` + `wg.Done()` to `wg.Go` |
| `buildtag`, `plusbuild`, `hostport` | build-constraint and address checks |

Each analyzer can be switched on alone: `go fix -rangeint ./...` applies only that one, and
`go fix -newexpr=false ./...` applies all the others.

Workflow from `api/`:

```bash
go fix -diff ./...     # print the patch; exits non-zero when there is one
go fix ./...           # apply it
gofmt -s -l .          # should print nothing
```

On 2026-12-07 the diff for this module touched `strings.Split` loops in `storage/s3.go` and
`content/content.go`, counted loops and a search loop in tests, and the `urlPtr`/`entryPtr`
helpers in `menus/menus_test.go`. It did not touch `sitecache.parseTags`, so the tool is a
starting point, not an inventory.

Your own helpers can join in: mark a function whose body is a better replacement for its call
sites with `//go:fix inline`, and the `inline` analyzer rewrites the callers.

## Changing code by hand

When a change needs judgement, keep it small and provable:

1. Find the effective version of the file: the `go` line, or a `//go:build go1.N` constraint if
   the file has one.
2. Change one idiom at a time, in the package your task already touches.
3. Make sure a test covers the code before and after. For a parser or a formatter, add a table
   case for the edge that might differ (empty input, trailing separator, no match).
4. Run `go vet -p 1 ./...` and the package tests, then `scripts/check.sh`.

## Errors

`errors.AsType` *(Go 1.26)* returns the match and a flag, so there is no target variable to
declare first:

```go
// before
var pgErr *pgconn.PgError
if errors.As(err, &pgErr) && pgErr.Code == "23505" {
	return ErrConflict
}

// after
if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
	return ErrConflict
}
```

The type argument must implement `error`. `errors.AsType[interface{ SQLState() string }]` does
not compile ("does not satisfy error (missing method Error)"), so code that matches by method
set, like `content.mapErr`, keeps `errors.As`.

## Pointers to values

`new` accepts an expression *(Go 1.26)* and returns a pointer to a copy of its value. Optional
fields such as a menu item's `URL *string` no longer need a helper:

```go
item := menus.Item{Label: label, URL: new("/" + label + "/")}
timeout := new(30 * time.Second) // *time.Duration
```

`new(T)` with a type still returns a pointer to the zero value. A test helper like
`func urlPtr(s string) *string { return &s }` can be deleted, or kept as a `//go:fix inline`
wrapper while callers move.

## Goroutines

`sync.WaitGroup.Go` *(Go 1.25)* does the `Add`, the `go` and the `Done` in one call:

```go
var wg sync.WaitGroup
for _, key := range keys {
	wg.Go(func() { purge(ctx, key) })
}
wg.Wait()
```

Use it only when the function has no error to report. If one goroutine panics the process still
dies, and if callers need the first error or a shared cancellation, use
`golang.org/x/sync/errgroup` instead. Since Go 1.22 each iteration has its own `key`, so the
closure above is safe without a copy.

To run cleanup work after the request that started it has ended, detach from its cancellation
but keep a bound:

```go
ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
defer cancel()
```

## Defaults with `cmp.Or`

`cmp.Or` *(Go 1.22)* returns its first argument that is not the zero value:

```go
mediaDir := cmp.Or(os.Getenv("MEDIA_DIR"), "/data/media")
limit := min(cmp.Or(requested, 50), 100)
```

It cannot tell "unset" from "set to zero". In the second line a request for `limit=0` becomes
50, which is what the list-endpoint rule wants; for a setting where 0 is meaningful (a TTL of 0
meaning "no cache"), check presence explicitly instead. All arguments are evaluated, so do not
pass a call with side effects or a costly computation as a fallback.

## Collections and iterators

- `slices.Contains`, `slices.Index`, `slices.SortFunc` with `cmp.Compare`, `slices.Clone` and
  `maps.Clone` replace most hand-written loops *(Go 1.21)*.
- Sorted map keys in one line *(Go 1.23)*: `langs := slices.Sorted(maps.Keys(byLang))`.
- A function returning `iter.Seq[T]` *(Go 1.23)* lets callers stop early without building a
  slice:

```go
func nonEmpty(parts []string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, p := range parts {
			if p == "" {
				continue
			}
			if !yield(p) {
				return
			}
		}
	}
}

segments := slices.Collect(nonEmpty(strings.Split(path, "/")))
```

The `yield` result must be checked: calling `yield` again after it returned false panics.
Prefer a plain slice when every caller needs all elements anyway; an iterator only pays off
when callers stop early or the source is large.

- `strings.SplitSeq`, `strings.FieldsSeq` and `strings.Lines` *(Go 1.24)* iterate without
  building a `[]string`. Use them only in a `for range`; if you need `len` or an index, keep
  `Split`.
- `sync.OnceValue` and `sync.OnceValues` *(Go 1.21)* wrap a lazy computation and its error in
  one variable.

## Files from input

`os.Root` *(Go 1.24)* confines every open to one directory, including through `..` and
symbolic links:

```go
root, err := os.OpenRoot(mediaDir)
if err != nil {
	return err
}
f, err := root.Open(key) // "../etc/passwd" fails
```

`storage.Local` validates keys itself in `path`. If that code is reworked, an `os.Root` held by
the store enforces the same rule in the operating system call instead of in string checks.

## Tests and benchmarks

- `t.Context()` *(Go 1.24)* is cancelled just before the test's cleanup functions run. Use it
  instead of `context.Background()` in tests.
- `for b.Loop() { ... }` *(Go 1.24)* replaces the `b.N` loop. Setup above the loop is not
  timed, and results inside it are kept alive, so no sink variable is needed.
- `testing/synctest.Test` *(Go 1.25)* runs a test in a bubble with a fake clock: `time.Sleep`
  returns as soon as every goroutine in the bubble is blocked, and `synctest.Wait` waits for
  that point. Debounce and timer tests then take no real time:

```go
func TestDebouncerFiresOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fired := 0
		d := &Debouncer{wait: 2 * time.Second, fire: func() { fired++ }}
		d.Trigger()
		time.Sleep(time.Second)
		d.Trigger()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if fired != 1 {
			t.Fatalf("fired %d times, want 1", fired)
		}
	})
}
```

  Goroutines and timers must be created inside the bubble. A real network connection or a
  database call is not "durably blocked", so keep synctest to in-memory code.
- `t.ArtifactDir()` *(Go 1.26)* gives a directory for files a test wants to keep when run with
  `-artifacts`.

## JSON

`api/` uses `encoding/json`. Two things to know:

- `omitempty` never omits a struct value, including `time.Time`. Use `omitzero` *(Go 1.24)* for
  a `time.Time` field that should disappear when unset. A `*time.Time` with `omitempty`, as in
  `content.Entry.PublishAt`, already works and needs no change.
- `encoding/json/v2` and `encoding/json/jsontext` exist only behind `GOEXPERIMENT=jsonv2` in Go
  1.25 and 1.26. Do not import them here. Go 1.27 makes the v2 implementation the engine behind
  `encoding/json`, with stricter input handling (for example duplicate object keys and invalid
  UTF-8); check <https://go.dev/doc/go1.27> and run the API tests against real payloads as part
  of that bump.

## UUIDs

Ids come from `github.com/google/uuid` (`uuid.New`, `uuid.Parse`, `uuid.NewString`), and pgx
scans `uuid` columns into `uuid.UUID`. Keep that dependency while the `go` line is 1.26. Go
1.27 adds a standard-library `uuid` package; when the line moves, compare its API with these
three calls and with pgx scanning before replacing the import.

## Generics

Write a type parameter when the same algorithm runs over several types and the alternative is
`any` with type assertions or copies of one function. Do not write one for a single caller.

```go
func Keyed[T any, K comparable](items []T, key func(T) K) map[K]T {
	m := make(map[K]T, len(items))
	for _, it := range items {
		m[key(it)] = it
	}
	return m
}

func SortedBy[T any, K cmp.Ordered](items []T, key func(T) K) []T {
	out := slices.Clone(items)
	slices.SortFunc(out, func(a, b T) int { return cmp.Compare(key(a), key(b)) })
	return out
}
```

- Use the standard constraints: `comparable`, `cmp.Ordered`, or a small interface. Do not import
  `golang.org/x/exp/constraints`.
- Check `slices`, `maps` and `cmp` before writing a generic helper; most already exist there.
- Type aliases can carry type parameters *(Go 1.24)*: `type Set[K comparable] = map[K]struct{}`.
- In Go 1.26 a method cannot declare its own type parameters; write a function instead.

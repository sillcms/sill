---
name: go-performance
description: >-
  Use when Go code in `api/` already works and has to get faster or use less memory: writing, running
  and comparing benchmarks (b.Loop, -benchmem, benchstat), reading CPU and heap profiles, removing
  allocations (preallocation, strings.Builder, sync.Pool, escape analysis), GOGC/GOMEMLIMIT and PGO,
  lock contention, buffered I/O, outbound HTTP client reuse, pgx query and pool cost, compiled regexps
  and request collapsing (singleflight). Trigger on latency, throughput, allocations, GC pressure,
  ns/op or allocs/op, pprof or benchstat output, the front door or page cache hot path, or a request
  to optimize Go code. Do NOT use for crashes, hangs or leaks (triaging-bugs), general Go rules
  (go-expert), Go version capability questions (modern-go), or performance work in the Astro site.
---

# Go performance

General Go rules live in `go-expert`; this skill is only about making correct code cheaper. The module is
on `go 1.26.0` with toolchain `go1.26.11` (`api/go.mod`, `api/Dockerfile`). Features below carry the Go
version that introduced them; for anything newer, check https://go.dev/doc/devel/release before relying on it.

## Where the hot paths are

Most of the cost a visitor pays is in a handful of places. Start there, and leave admin-only code alone
unless a profile says otherwise.

- **Front door** (`api/internal/sitecache/frontdoor.go`): `frontDoor.handle` runs for every public page,
  including the sitemap files and markdown mirrors. A hit is `MemoryStore.Get` plus `writeEntry`; a miss
  goes through `renderGroup.Do` to the Astro renderer.
- **Page cache** (`sitecache/store.go`): `MemoryStore` is a byte-bounded LRU behind one `sync.Mutex`;
  `Get` and `Set` both deep-copy the `Entry`.
- **Redirects** (`sitecache/redirects.go`): `RedirectCache` answers from an in-memory map and is reloaded
  by the purge listener, so a lookup never touches PostgreSQL.
- **Public reads** (`content/public.go`, `terms/public.go`, `menus`): keyset listings and the batched
  `= ANY($1::uuid[])` lookups that fill translations and term summaries.

AGENTS.md: any new database query on a front-door or public route, even one that runs only on the first
request, needs a stated reason. Prefer an existing query, a batch, or an in-memory snapshot refreshed by
the purge listener (the `RedirectCache` pattern).

## Measure first

Guessing where time goes is usually wrong. Every change follows one loop:

1. Name the number you want to move: p99 latency of a cache hit, allocs per request, heap size, CPU.
2. Write a benchmark that exercises exactly that path, one function per benchmark.
3. Record a baseline: `scripts/bench.sh ./internal/sitecache BenchmarkX baseline`.
4. Profile the benchmark to find the cause (see [benchmarking.md](references/benchmarking.md)).
5. Make one change.
6. Compare it: `scripts/bench.sh ./internal/sitecache BenchmarkX compare`. The script reruns the benchmark with `-count 10` and prints only the significant benchstat rows.
7. Put the relevant benchstat rows in the PR description. A change with no significant delta is reverted.

In review, raise performance only for code that runs per request, per job or per row. A slower admin
form is not worth a more complicated one.

## First, is the time even in Go?

A front-door miss spends most of its life waiting on the renderer; a slow listing waits on PostgreSQL.
Shaving allocations off Go code there changes nothing. Check before optimizing:

- A CPU profile that is small next to wall-clock latency means the request is waiting, not computing.
- A goroutine profile with many goroutines in `net/http.(*persistConn)` or pgx reads means outbound I/O.
- The request log's cache status (`hit`, `miss`, `stale`, `bypass`) tells you which path a slow request took.

Then pick the fix by what the profile shows:

| What the profile or metric shows | Where to look |
|---|---|
| `runtime.mallocgc`, `growslice`, `newobject` high in CPU; large `alloc_space` | Allocations: [optimization-patterns.md](references/optimization-patterns.md#fewer-allocations) |
| One of our functions dominates `flat` CPU | Its algorithm first (a map instead of a scan), then the loop body |
| GC above a few percent of CPU, heap near the container limit | [GC and runtime settings](#gc-and-runtime-settings) |
| Goroutines parked on HTTP or pgx reads | Upstream latency, pool size, batching: [HTTP and the database](#http-and-the-database) |
| Many requests doing the same render or query at once | Collapse them: [optimization-patterns.md](references/optimization-patterns.md#collapsing-duplicate-work) |
| `sync.(*Mutex).Lock` hot in the mutex profile | Shorter critical sections: [optimization-patterns.md](references/optimization-patterns.md#locks) |

## Benchmarks

`b.Loop` *(Go 1.24+)* is the default for new benchmarks: only the loop body is timed, and its calls are
kept even when the result is unused. Go 1.26 also lets the compiler inline inside the `b.Loop` body.

```go
func BenchmarkMemoryStoreGet(b *testing.B) {
	store := NewMemoryStore(64 << 20)
	ctx := context.Background()
	entry := Entry{
		Body:   bytes.Repeat([]byte("x"), 32<<10),
		Header: map[string][]string{"Content-Type": {"text/html; charset=utf-8"}},
		Tags:   []string{"entry:42", "menu:main"},
	}
	if err := store.Set(ctx, "/en/hello/", entry); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, ok, _ := store.Get(ctx, "/en/hello/"); !ok {
			b.Fatal("miss")
		}
	}
}
```

- Put benchmarks for `store.go` in `store_bench_test.go`, in the order of the functions they measure.
- Size inputs like production: a 32 KiB page body behaves differently from `"hello"`.
- Keep the code under test free of `testing` calls in the hot part of the loop body; check results
  once, cheaply, as above.
- Run benchmarks one package at a time, never next to another heavy job, and never several variants at
  once on one machine.
- `benchstat` prints `~` when it cannot tell the two runs apart. Then there is no improvement to claim;
  raise `-count` once, and if it stays `~`, drop the change.
- Compare runs only on the same machine and the same toolchain. After a Go upgrade, re-record the baseline.

Flags, sub-benchmarks, `RunParallel`, interleaved runs and profiles: [benchmarking.md](references/benchmarking.md).

## Allocations

The garbage collector is cheap per object but not free, and on a cache hit it is often the largest cost
left. Fewer allocations per request usually beats any CPU micro-tuning.

- Size slices and maps when the length is known: `make([]uuid.UUID, 0, len(entries))`, as
  `PublishedTranslations` does.
- Build strings with `strings.Builder` (call `Grow` when the size is predictable) or `strconv.Append*`
  into a reused `[]byte`. `fmt.Sprintf` in a per-request loop is a smell.
- Look the key up once: `v, ok := m[k]` instead of a membership test followed by a read.
- Values stored in an interface (`any`, `slog.Any`, `error`) usually move to the heap. On hot paths
  prefer typed `slog.String`/`slog.Int` attributes and sentinel errors over `fmt.Errorf` for expected cases.
- A small subslice of a big buffer keeps the whole buffer alive. Copy (`bytes.Clone`, `strings.Clone`)
  what you keep long term.
- Check what escapes: `go build -gcflags=-m ./internal/sitecache 2>&1 | grep -E 'escapes|moved to heap'`.

`sync.Pool` is for short-lived, frequently allocated scratch objects in a measured hot path:

- Store pointers (`*bytes.Buffer`, `*[]byte`), so `Put` does not allocate an interface box itself.
- Reset before reuse, and drop oversize buffers instead of returning them, or one huge page pins memory.
- Never let a pooled buffer escape: copy the bytes out before `Put`. Never pool something the caller
  keeps, such as an `Entry.Body` stored in the page cache.
- The pool may drop anything at any GC. It is a cache of garbage, not a free list.

Examples for each: [optimization-patterns.md](references/optimization-patterns.md).

## GC and runtime settings

Lower the allocation rate first; tuning hides it but does not remove it.

- **`GOMEMLIMIT`** *(Go 1.19+)*: a soft heap limit. In a container, set it to roughly 80-90% of the
  memory limit so the collector works harder before the kernel kills the process. Leave room for the
  page cache bound (`PAGE_CACHE_MAX_MB`), goroutine stacks and non-heap memory.
- **`GOGC`** (default 100): higher means fewer collections and a bigger heap. Change it only with a
  benchmark or production metric that shows GC CPU as the problem. `GOGC=off` without a `GOMEMLIMIT`
  grows the heap until the process dies; heap ballast arrays are obsolete since `GOMEMLIMIT`.
- **`GOMAXPROCS`** *(Go 1.25+)*: the runtime follows the container's CPU limit on Linux and adjusts when
  it changes. Do not add `automaxprocs`.
- **GC implementation** *(Go 1.26)*: the Green Tea collector is the default. GC numbers recorded on
  Go 1.25 are not a baseline for 1.26.
- **PGO** *(Go 1.21+)*: a representative CPU profile saved as `api/cmd/server/default.pgo` is picked up
  by `go build`. Expect a few percent, mostly from inlining and devirtualizing hot interface calls such
  as `Store.Get`. Steps in [benchmarking.md](references/benchmarking.md#profile-guided-optimization).
- Diagnose GC with `GODEBUG=gctrace=1` (one line per cycle) or `runtime/metrics`, not with guesses.

## HTTP and the database

- **Outbound HTTP.** Reuse one `http.Client` per upstream for the life of the process. The default
  transport keeps only 2 idle connections per host (`MaxIdleConnsPerHost`); a front door that renders
  many pages at once from one origin needs more, or it pays a new connection per miss. Read the body to
  EOF and close it, or the connection is not reused. `frontDoor.fetchPathFrom` reads the whole body with
  `io.ReadAll` because the result is cached; streaming fits only bodies that are not kept.
- **No N+1.** A loop that runs one query per entry becomes one query with `= ANY($1::uuid[])` and a
  map from id to result, as `terms.Store.SummariesForEntries` does. For many writes, use `pgx.Batch`
  (one round trip) or `CopyFrom` (bulk insert).
- **Keyset, not offset**, for deep listings: `ListPublishedKeyset` seeks on `(published_at, id)`, so page
  500 costs the same as page 1.
- Name the columns the caller needs; a `body` column you do not use is the biggest one to skip.
- A slow query is answered by `EXPLAIN (ANALYZE, BUFFERS)` and usually an index, not by Go changes.
- **pgxpool**: a pool that is too small queues requests (`AcquireDuration`, `EmptyAcquireCount` in
  `pool.Stat()`); one that is too big just moves the queue into PostgreSQL. Measure before resizing.
- **Collapse duplicate work.** `renderGroup.Do` makes concurrent misses for one URL render once. Any new
  stampede-prone path (an expensive public listing, a remote fetch) should do the same; give the shared
  call its own timeout rather than the first caller's request context.

## Red flags in review

| Red flag | Fix |
|---|---|
| "Faster" claim with no benchmark or profile | Measure first; paste benchstat rows |
| Benchmark result from one run, or `-count` below 6 | `-count 10` and benchstat |
| Before and after recorded on different machines or Go versions | Re-run both on one toolchain |
| `b.N` loop with setup inside the timed region | `b.Loop`, setup above the loop |
| New query on a front-door or public route | Batch, reuse an existing query, or cache with purge |
| Query inside a loop over entries, terms or menu items | One `= ANY($1)` query, or `pgx.Batch` |
| `http.Get`, `http.DefaultClient`, or a client built per request | Shared client with timeouts and a tuned transport |
| `regexp.MustCompile` or `template.Parse` inside a handler | Package-level variable, compiled once |
| `fmt.Sprintf` or `slog.Any` in a per-request loop | `strings.Builder`, `strconv`, typed `slog` attributes |
| `sync.Pool` holding values, huge buffers, or bytes the caller keeps | Pointer types, size cap, copy out before `Put` |
| I/O or a database call while holding a mutex | Do the work first, lock only to publish the result |
| `GOGC=off`, or a ballast array | `GOMEMLIMIT` |
| Shared render or fetch bound to the first caller's ctx | `context.WithoutCancel` plus its own timeout |
| `unsafe` or `reflect` tricks without a measured win | Plain code |

## Deep dives

- [references/benchmarking.md](references/benchmarking.md): writing and running benchmarks, benchstat,
  profiles, escape analysis and inlining, PGO.
- [references/optimization-patterns.md](references/optimization-patterns.md): allocation, strings,
  logging, `sync.Pool`, buffered I/O, regexps, HTTP clients, pgx, collapsing duplicate work, locks, GC.

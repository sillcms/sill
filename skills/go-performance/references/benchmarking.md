# Benchmarks, profiles and the compiler's view

How to produce a number you can trust, find out what it is made of, and check what the compiler did.
Commands run from `api/`. Keep `-p 1` (AGENTS.md: no parallel builds).

- [Writing a benchmark](#writing-a-benchmark)
- [Running](#running)
- [Comparing with benchstat](#comparing-with-benchstat)
- [Profiles from a benchmark](#profiles-from-a-benchmark)
- [Escape analysis and inlining](#escape-analysis-and-inlining)
- [Profile-guided optimization](#profile-guided-optimization)

## Writing a benchmark

Put benchmarks in a `_bench_test.go` file named after the source file they measure
(`store.go` → `store_bench_test.go`), in the same order as the functions in that file. Fixtures sized for
measurement stay out of the unit tests, and `go test` without `-bench` never runs them.

### `b.Loop`

Since Go 1.24, write `for b.Loop() { ... }`. The framework times only the loop, so setup above it is
free, and it keeps the arguments and results of calls in the body alive, so the compiler cannot delete
the work you meant to measure. Go 1.26 removed the earlier restriction on inlining inside that body.

The older `for i := 0; i < b.N; i++` form still works and is fine to leave in existing benchmarks. It
needs `b.ResetTimer()` after setup, and a package-level sink variable when the result is otherwise
unused, or the call may be optimized away. Do not mix the two forms in one benchmark.

### Sizes as sub-benchmarks

Run the same code over a few realistic sizes with `b.Run`, and report a throughput metric when it
helps the reader:

```go
func BenchmarkEntrySize(b *testing.B) {
	for _, tags := range []int{1, 16, 256} {
		b.Run(fmt.Sprintf("tags=%d", tags), func(b *testing.B) {
			entry := Entry{Body: make([]byte, 16<<10)}
			for i := range tags {
				entry.Tags = append(entry.Tags, "term:"+strconv.Itoa(i))
			}
			for b.Loop() {
				entrySize("/en/blog/", entry)
			}
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "entries/s")
		})
	}
}
```

`b.ReportAllocs()` adds `B/op` and `allocs/op` for one benchmark; `-benchmem` adds them for all.

### Concurrency

For code that many requests hit at once, such as `MemoryStore.Get` behind its mutex, measure it under
`b.RunParallel`. Each goroutine gets its own `*testing.PB`; anything mutable belongs inside the closure.

```go
func BenchmarkMemoryStoreGetParallel(b *testing.B) {
	store := NewMemoryStore(64 << 20)
	ctx := context.Background()
	if err := store.Set(ctx, "/", Entry{Body: make([]byte, 32<<10)}); err != nil {
		b.Fatal(err)
	}
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, ok, _ := store.Get(ctx, "/"); !ok {
				b.Error("miss")
				return
			}
		}
	})
}
```

Run it with `-cpu 1,4,8`: if `ns/op` grows with the CPU count, the lock is the bottleneck, not the work.
Use `b.Error` plus `return` inside `RunParallel` workers; `b.Fatal` must only be called from the
benchmark goroutine.

## Running

```bash
go test -p 1 -run '^$' -bench 'BenchmarkMemoryStore' -benchmem -count 10 ./internal/sitecache | tee /tmp/old.txt
```

| Flag | What it does |
|---|---|
| `-run '^$'` | Skip the unit tests, so only benchmarks run |
| `-bench <regexp>` | Choose benchmarks by name; `.` runs all of them |
| `-benchmem` | Report `B/op` and `allocs/op` |
| `-count N` | Repeat each benchmark N times, which is what benchstat needs |
| `-benchtime 2s` or `100x` | Run for a time, or an exact number of iterations |
| `-cpu 1,4` | Repeat under different `GOMAXPROCS` values |
| `-cpuprofile`, `-memprofile`, `-mutexprofile`, `-blockprofile` | Write a profile of the run |
| `-trace trace.out` | Write an execution trace |

A result line reads `BenchmarkMemoryStoreGet-8  412345  2903 ns/op  33216 B/op  5 allocs/op`: name
with the `GOMAXPROCS` suffix, iterations, time per operation, bytes allocated per operation, heap
allocations per operation. Here the 32 KiB body copy that `Get` makes shows up directly in `B/op`.

## Comparing with benchstat

Install once: `go install golang.org/x/perf/cmd/benchstat@latest`. Then `benchstat /tmp/old.txt /tmp/new.txt`.

How to read a row:

- The first number in each column is the **median** of the runs; `± 2%` is the half-width of its 95%
  confidence interval. Above about 5% the machine is too noisy to trust small deltas.
- `vs base` is the change from the first file. Negative is better for time and memory.
- `p=0.002 n=10`: a p-value below 0.05 means the difference is unlikely to be noise; `n` is the number
  of samples used.
- `~` means no detectable difference. Do not report it as a win.

How many runs: 6 is the minimum for a rough answer, 10 is the default before a merge, and 20 or more
when you are looking for a change under 5%. Choose the count before you look at results; re-running
until `~` disappears is fishing for a false positive.

Sequential runs (all old, then all new) pick up drift from heat and background load. Interleave them
with pre-built test binaries:

```bash
go test -c -o /tmp/old.test ./internal/sitecache   # before the change
go test -c -o /tmp/new.test ./internal/sitecache   # after the change
for i in $(seq 10); do
  /tmp/old.test -test.run '^$' -test.bench BenchmarkMemoryStoreGet -test.benchmem >> /tmp/old.txt
  /tmp/new.test -test.run '^$' -test.bench BenchmarkMemoryStoreGet -test.benchmem >> /tmp/new.txt
done
benchstat /tmp/old.txt /tmp/new.txt
```

To see how noisy a machine is, compare the baseline binary against itself once. Any delta it reports
is the floor below which you cannot claim anything. Put the rows that matter, with the `goos`,
`goarch` and `cpu` header, in the PR description.

## Profiles from a benchmark

No server is needed: the benchmark writes the profile.

```bash
go test -p 1 -run '^$' -bench BenchmarkMemoryStoreGet -cpuprofile /tmp/cpu.out ./internal/sitecache
go tool pprof -top /tmp/cpu.out

go test -p 1 -run '^$' -bench BenchmarkMemoryStoreGet -memprofile /tmp/mem.out ./internal/sitecache
go tool pprof -sample_index=alloc_space -top /tmp/mem.out
go tool pprof -http=:0 /tmp/mem.out   # flame graph and source view in the browser
```

- In `top`, **flat** is time spent in the function's own code and **cum** includes everything it calls.
  A function with high cum and low flat is a caller; follow it down with `list FuncName`.
- For heap profiles, `alloc_space` and `alloc_objects` count everything allocated during the run (GC
  pressure); `inuse_space` counts what was still live at the end (memory growth). Pick the one that
  matches the question.
- `runtime.mallocgc`, `runtime.growslice` and `runtime.memmove` near the top of a CPU profile point at
  allocations or copies; use the heap profile to find which line makes them.
- `-mutexprofile` and `-blockprofile` show where goroutines wait on locks and channels.

The server does not expose `net/http/pprof`, and it must never be mounted on the front door or the
admin API. To profile a running process locally, start a separate listener bound to `127.0.0.1`
in a throwaway branch.

## Escape analysis and inlining

```bash
go build -gcflags='-m' ./internal/sitecache 2>&1 | grep -E 'escapes to heap|moved to heap'
go build -gcflags='-m=2' ./internal/sitecache 2>&1 | grep 'cannot inline'
```

- `moved to heap: x` means a local variable is heap-allocated; `x escapes to heap` means a value
  reaches the heap through some path. `-m=2` explains each decision.
- Typical causes: returning a pointer to a local, storing a value in an interface (`any`, `error`,
  `fmt` and `slog.Any` arguments), capture by a closure that outlives the call, sending a pointer on a
  channel, and slices whose size is not known at compile time.
- `can inline f` and `inlining call to f` confirm the call disappears. `cannot inline f: function too
  complex` gives the cost against the budget (80). Some constructs, such as `recover`, block
  inlining outright; `-m=2` names the reason, so check rather than assume.
- An escape is a cost only if the profile says so. Rewriting code to stay on the stack is worth it on
  a per-request path that the benchmark shows allocating.

## Profile-guided optimization

Go 1.21 and later use a CPU profile at build time to inline and devirtualize what is hot in production.

1. Capture a CPU profile of the server under representative traffic (mostly cache hits and misses on
   the front door, a realistic mix of admin calls), 30 seconds or more, from the local listener above
   or from a load test.
2. Save it as `api/cmd/server/default.pgo`. `go build` picks it up automatically (`-pgo=auto`), so the
   Dockerfile needs no change.
3. Benchmark with and without it: `go test -pgo=off` versus `go test -pgo=cmd/server/default.pgo`.
4. Refresh the profile after large changes to the hot path; a stale profile only optimizes code that
   is no longer hot. Commit it with a note on how it was captured.

Expect a single-digit percentage. It is not a replacement for fixing a hot spot the profile already
shows.

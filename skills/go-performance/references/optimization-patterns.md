# Optimization patterns for go-cms

Each pattern names the profile signal that justifies it. Without that signal, leave the simpler code
in place. Examples use this repository's code; where a snippet is a proposed change, it says so.

- [Fewer allocations](#fewer-allocations)
- [Strings, headers and logging](#strings-headers-and-logging)
- [sync.Pool](#syncpool)
- [Buffered I/O](#buffered-io)
- [Compiled once: regexps and constant values](#compiled-once-regexps-and-constant-values)
- [Outbound HTTP](#outbound-http)
- [pgx](#pgx)
- [Collapsing duplicate work](#collapsing-duplicate-work)
- [Locks](#locks)
- [GC tuning](#gc-tuning)

## Fewer allocations

**Signal:** `runtime.mallocgc` or `runtime.growslice` high in the CPU profile; one site leads
`alloc_space` in the heap profile.

When the final length is known or bounded, allocate once. `content.Store.PublishedTranslations` sizes
both its slice and its dedupe map from the input:

```go
groups := make([]uuid.UUID, 0, len(entries))
seen := make(map[uuid.UUID]bool, len(entries))
for _, entry := range entries {
	if !seen[entry.TranslationGroup] {
		seen[entry.TranslationGroup] = true
		groups = append(groups, entry.TranslationGroup)
	}
}
```

An `append` loop without a capacity reallocates and copies about log2(n) times; a map without a hint
rehashes as it grows. With an upper bound instead of an exact length, use the bound.

- Reuse a scratch slice across iterations with `buf = buf[:0]`; the capacity survives.
- Avoid intermediate slices you only range over. `strings.SplitSeq` *(Go 1.24+)* yields the parts
  without building a `[]string`, so the front door's `parseTags` could become:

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
  ```

- Deep copies cost as much as the data. `MemoryStore.Get` copies the whole page body on every hit so
  no caller can change what is cached. That is a deliberate safety choice; removing the copy would need
  entries that are never mutated after `Set`, which `PurgeTags` currently does in place.
- A long-lived subslice keeps the whole backing array alive. Clone it if the source was large.

## Strings, headers and logging

**Signal:** `fmt.(*pp).doPrintf`, `strconv` or `runtime.concatstrings` in a per-request profile.

- A value that depends only on configuration is computed once. `NewApp` turns the cache TTL into the
  `Cache-Control` string a single time (`cacheControlValue`) and stores it on `frontDoor`; do the same for
  any header built from settings.
- For numbers, `strconv.Itoa` and `strconv.AppendInt` beat `fmt.Sprintf("%d")`, as
  `setPublicAPIRateHeaders` does.
- Joining a few strings with `+` is fine and is what `joinPaths` does. In a loop, use a
  `strings.Builder` and call `Grow` when you can estimate the size:

  ```go
  func cacheTagHeader(tags []string) string {
  	n := len(tags)
  	for _, tag := range tags {
  		n += len(tag)
  	}
  	var b strings.Builder
  	b.Grow(n)
  	for i, tag := range tags {
  		if i > 0 {
  			b.WriteByte(',')
  		}
  		b.WriteString(tag)
  	}
  	return b.String()
  }
  ```

  For a plain separator `strings.Join` already does exactly this; write the loop only when each part
  needs work of its own.
- `slog` evaluates its arguments before it checks the level. Typed attributes (`slog.String`,
  `slog.Int`) avoid the interface boxing of `slog.Any` and loose key-value pairs, and
  `slog.LogAttrs` avoids building the variadic slice:

  ```go
  logger.LogAttrs(ctx, slog.LevelDebug, "page cache miss",
  	slog.String("path", path), slog.Int("bytes", len(entry.Body)))
  ```

  Never pre-format with `fmt.Sprintf` for a log line: that work happens even when debug is off.

## sync.Pool

**Signal:** the heap profile shows many short-lived allocations of the same scratch type (a buffer, an
encoder) on a hot path, and the benchmark confirms the allocation count.

A proposed example: a per-request JSON response encoded through a pooled buffer.

```go
var jsonBuffers = sync.Pool{New: func() any { return new(bytes.Buffer) }}

const maxPooledBuffer = 64 << 10

func encodeJSON(w io.Writer, v any) error {
	buf := jsonBuffers.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		// A buffer grown by one huge response would otherwise stay pinned in the pool.
		if buf.Cap() <= maxPooledBuffer {
			jsonBuffers.Put(buf)
		}
	}()
	if err := json.NewEncoder(buf).Encode(v); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}
```

- Pool a pointer type. Putting a `[]byte` or a struct value into the pool's `any` allocates a box on
  every `Put`, which undoes the saving.
- `Reset` on the way out of the pool, not only on the way in, if the object holds references that
  would keep other data alive.
- The bytes must not outlive the `Put`. `w.Write` above copies them; returning `buf.Bytes()` to the
  caller would hand out memory another request is about to overwrite. A body stored in the page cache
  is kept, so it is never pooled.
- Cap what goes back. Without the size check, one large response keeps its buffer for every later use.
- The pool empties itself across garbage collections. Never rely on it holding anything, and do not
  use it for objects that are expensive to set up and rare to use; a plain field is simpler.

## Buffered I/O

**Signal:** many small `read`/`write` syscalls in a trace or CPU profile, or a writer called once per
line or item.

- Wrap a raw `io.Reader` or `io.Writer` that receives many small operations in `bufio`. `serveMedia`
  wraps the stored object in `bufio.NewReader` so it can `Peek(512)` bytes for content sniffing without
  consuming them, then streams the same reader to the visitor.
- `bufio.Writer` holds data until `Flush`. Check the error from `Flush`: it is where a failed write
  surfaces.
- `bufio.Scanner` rejects tokens longer than 64 KiB by default; for long lines, call `Buffer` with a
  larger maximum or use `bufio.Reader.ReadString`.
- Do not buffer what is already buffered or already a single large write: `io.Copy` to a response
  writer needs no extra layer.

## Compiled once: regexps and constant values

**Signal:** `regexp.compile` or `regexp/syntax` in a CPU profile.

Compile patterns at package level, where they are built once and are safe for concurrent use, as
`content` (`slugRe`) and `menus` (`locationRe`) do:

```go
var slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
```

Go's `regexp` guarantees linear time but is not fast. For a check that runs on every request, a small
byte loop or `strings` functions usually win; measure both if it matters. The same rule covers lookup
tables: `imageFormats` and `imageQualities` in the front door are package-level maps, not rebuilt
per request.

## Outbound HTTP

**Signal:** goroutines waiting in `net/http.(*Transport).getConn` or dialling; new TCP or TLS
handshakes per front-door miss.

- One client per upstream, created at startup and shared. The transport holds the connection pool, so
  a client created per request throws the pool away.
- The default transport keeps at most 2 idle connections per host. The front door sends every miss to
  one renderer origin, so under concurrent misses most connections are closed after use and reopened.
  A tuned transport for that case (a proposed change to `NewApp`, which currently uses `&http.Client{}`):

  ```go
  transport := http.DefaultTransport.(*http.Transport).Clone()
  transport.MaxIdleConnsPerHost = 64
  transport.ResponseHeaderTimeout = timeout
  client := &http.Client{Transport: transport}
  ```

  `Clone` keeps the default dialer, proxy and TLS settings; set only what you measured a reason for.
- Connections return to the pool only after the body has been read to EOF and closed. When you do
  not need the body, `io.Copy(io.Discard, resp.Body)` before `Close`; bound it with `io.LimitReader`
  if the peer is not trusted.
- Every outbound call has a deadline: the client's `Timeout`, or a context with a timeout, as
  `fetchPathFrom` does with `d.timeout`.

## pgx

**Signal:** many short queries per request in the logs or traces; pgx read frames under a goroutine
profile; an `EXPLAIN` showing sequential scans.

Replace one query per item with one query for all of them. `terms.Store.SummariesForEntries` loads the
terms of a whole page of entries at once:

```go
rows, err := s.pool.Query(ctx, `SELECT et.entry_id, t.id, t.taxonomy, t.slug, t.name
	FROM terms t
	JOIN entry_terms et ON et.term_id = t.id
	JOIN entries e ON e.id = et.entry_id AND e.lang = t.lang
	WHERE et.entry_id = ANY($1::uuid[])
	ORDER BY t.taxonomy, t.name`, entryIDs)
```

and groups the rows into a `map[uuid.UUID][]Summary`. Calling the single-entry `SummariesForEntry`
in a loop over a listing would cost one round trip per entry instead.

- Several unrelated statements in one round trip: `pgx.Batch` with `pool.SendBatch`. Many rows in:
  `pool.CopyFrom`. Both still take values as parameters only.
- Select the columns the caller uses. Listings that do not show `body` should not fetch it.
- Deep pagination uses a keyset (`ListPublishedKeyset` seeks on `(published_at, id)`); `OFFSET` makes
  the database read and discard every skipped row.
- Before changing Go code for a slow query, run `EXPLAIN (ANALYZE, BUFFERS)` on it with realistic
  parameters. A missing index is the usual answer, and it goes in a new migration.
- Close `rows` (or use `pgx.CollectRows`), and check `rows.Err()`. A leaked `rows` holds its pool
  connection until the context ends.
- Size the pool from `pool.Stat()`: rising `EmptyAcquireCount` and `AcquireDuration` mean requests
  are waiting for a connection.

## Collapsing duplicate work

**Signal:** a goroutine profile with many goroutines blocked on the same render or query; spikes of
identical upstream calls right after a purge.

When a popular page is purged, every visitor misses at once. `renderGroup.Do` in the front door lets
the first miss for a URL render and makes the rest wait for its result. It also hands a non-shareable
response (one with a cookie, or `private`) only to the caller that asked for it, and releases waiters
if the render panics.

For other stampede-prone work, the general tool is `golang.org/x/sync/singleflight`. It is in the
module graph only indirectly today, so importing it is a new direct dependency that needs a one-line
reason in the report. The pattern, on a hypothetical per-language term count:

```go
var termCounts singleflight.Group

func (s *Service) countsFor(ctx context.Context, lang string) (map[string]int, error) {
	ch := termCounts.DoChan(lang, func() (any, error) {
		// The shared call must not die with whichever request started it.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return s.store.CountByTerm(ctx, lang)
	})
	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(map[string]int), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
```

- The key must include everything that changes the result (language, filters, the caller's
  permissions); two callers that should see different data must never share a key.
- `DoChan` lets each caller give up on its own deadline while the shared call finishes for the rest.
- The result is shared: callers must not modify it. Return a copy if they might.
- `Forget(key)` makes the next caller start a fresh call, for example after a purge.

## Locks

**Signal:** `sync.(*Mutex).Lock` or `sync.(*RWMutex).RLock` high in `-mutexprofile`; `ns/op` in a
`RunParallel` benchmark rising with `-cpu`.

- Hold a lock only to read or publish shared state, never across I/O. `RedirectCache.Reload` queries
  the database and builds the new map first, then takes the write lock just to swap the pointer.
- For read-mostly data replaced as a whole, `atomic.Pointer[T]` removes the lock from the read path
  entirely:

  ```go
  type redirectSnapshot struct {
  	byPath atomic.Pointer[map[string]redirects.Redirect]
  }

  func (s *redirectSnapshot) lookup(path string) (redirects.Redirect, bool) {
  	m := s.byPath.Load()
  	if m == nil {
  		return redirects.Redirect{}, false
  	}
  	r, ok := (*m)[path]
  	return r, ok
  }
  ```

  The stored map must never be modified after `Store`; every reload builds a new one.
- `RWMutex` helps only when reads are long and writes rare. For a short critical section it can be
  slower than `Mutex`; measure both.
- `MemoryStore` uses one `Mutex` because `Get` moves the item to the front of the LRU list, which is a
  write. If that lock shows up, the options are sharding the store by key hash (each shard with its
  own lock and byte budget) or approximating recency so reads stop writing. Both change behaviour, so
  they need the benchmark first.
- Keep periodic maintenance short or incremental. `publicAPIRateLimiter.sweep` walks every bucket
  under the lock, which is fine only because it runs rarely.

## GC tuning

**Signal:** `GODEBUG=gctrace=1` shows frequent cycles or GC above a few percent of CPU, after the
allocation work above is done.

- Set `GOMEMLIMIT` in the deployment environment to around 80-90% of the container's memory limit.
  The page cache is bounded by `PAGE_CACHE_MAX_MB`, so the live heap is mostly that plus a margin;
  leave headroom for stacks and runtime overhead.
- Raise `GOGC` only when GC CPU is the measured problem and memory is spare, and keep `GOMEMLIMIT` set
  so a higher `GOGC` cannot grow the heap without bound.
- `GOGC=off` and ballast arrays are not used: `GOMEMLIMIT` gives the same effect safely.
- `debug.SetGCPercent` and `debug.SetMemoryLimit` exist for code-driven tuning; environment variables
  are simpler to change and to see.

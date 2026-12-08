# Safety: deep dive

Code that builds and passes `go vet` can still panic, lose data or return a wrong answer at runtime. This file collects the cases that show up in `api/`. Problems an attacker can trigger are in [security.md](security.md).

## Contents

- [nil values](#nil-values)
- [Slices and maps](#slices-and-maps)
- [Numbers and strings](#numbers-and-strings)
- [Durations and instants](#durations-and-instants)
- [defer and closing things](#defer-and-closing-things)
- [Loop variables](#loop-variables)
- [Zero values and JSON](#zero-values-and-json)
- [pgx: rows, nulls and transactions](#pgx-rows-nulls-and-transactions)

## nil values

**An interface holding a nil pointer is not a nil interface.** An interface value has a dynamic type and a value, and `== nil` is true only when both are unset. Returning a typed nil pointer through an `error` result sets the type:

```go
// Wrong: the result is never nil, because it carries the type *ValidationError.
func checkSlug(slug string) error {
	var verr *ValidationError
	if slug == "" {
		verr = &ValidationError{Field: "slug", Msg: "required"}
	}
	return verr
}

// Right: the success path returns the untyped nil.
func checkSlug(slug string) error {
	if slug == "" {
		return &ValidationError{Field: "slug", Msg: "required"}
	}
	return nil
}
```

Give such functions an `error` result type, not `*ValidationError`, so there is no typed nil to leak in the first place.

| Operation | nil map | nil slice | nil channel | nil pointer |
|-----------|---------|-----------|-------------|-------------|
| Read / index | zero value | **panic** (out of range) | blocks forever | **panic** |
| Write | **panic** | **panic** (out of range) | blocks forever | **panic** |
| `len` / `range` | 0 / no iterations | 0 / no iterations | 0 / blocks forever | — |
| `append` | — | works | — | — |

- Create a map before the first write: in the constructor, or in the method that writes when the zero value must stay usable.
- Use the two-result type assertion `v, ok := x.(T)`; the one-result form panics when the type is wrong.
- Optional data arrives as pointers: a nullable column scanned into `*string` or `*time.Time`, a JSON field such as `terms.Term.ParentID`. Test for nil before you follow one.

## Slices and maps

**Two appends to one slice can share memory.** When the slice has spare capacity, `append` writes into it instead of allocating, so results built from the same starting slice see each other's elements:

```go
tags := make([]string, 1, 8) // spare capacity
first := append(tags, "entry:1")
second := append(tags, "entry:2") // first[1] is now "entry:2" too

// Trim the capacity first, so each append allocates its own array.
first = append(slices.Clip(tags), "entry:1")
```

- A short slice taken from a large one keeps the large array alive for as long as the short slice lives. Copy what you keep with `slices.Clone`, for example a few bytes cut from an uploaded file.
- A slice or map that a method returns, or that a caller passes in to be stored, is shared memory. When the type owns that data, store and return copies (`slices.Clone`, `maps.Clone`), and take the copy while holding the lock that guards it. The copy is one level deep: cloning a `[]*Entry` still shares each `Entry`.
- `range` over a map visits keys in a different order each run. When order shows up in output (a sitemap, a cache tag header, a test golden file), collect and sort the keys: `slices.Sorted(maps.Keys(m))`.
- A map read and written from more than one goroutine without a lock makes the runtime stop the program with `fatal error: concurrent map writes`. That is not a panic, so `recover` cannot catch it. Protect the map with a `sync.Mutex` or `sync.RWMutex`; `go test -race` finds the cases tests reach.
- Inside a `range` over a map, `delete` on the map is allowed. A key added during the loop may or may not come up later in the same loop, so don't rely on either.

## Numbers and strings

- Converting to a smaller integer type keeps only the low bits and reports nothing: an `int64` above `math.MaxInt32` becomes a negative `int32`. Compare against the target's limits before converting, or parse straight into the size you need with the `bitSize` argument of `strconv.ParseInt`, which then rejects out-of-range input.
- Integer arithmetic wraps on overflow without any error. When a request value feeds a multiplication or an offset (`page * limit`), clamp the inputs first, as list endpoints do with `limit`.
- Dividing an integer by zero panics. Check the divisor whenever it can be zero, for example a count of rows.
- Floating-point results carry rounding error, so two computations of the same value can differ in the last bits. Test closeness against an epsilon that suits the data instead of using `==`.
- A Go string is bytes. `len(s)` and `s[i]` work on bytes, so a slug or title with non-ASCII letters is longer in bytes than in characters, and cutting it at a byte offset can split a character. Count with `utf8.RuneCountInString`, and loop with `for i, r := range s` to get runes.

## Durations and instants

- A parameter or field that means a length of time has type `time.Duration`. A bare number converts to nanoseconds without complaint, so `time.Sleep(5)` sleeps five nanoseconds; write `5 * time.Second`.
- Settings are parsed with `time.ParseDuration`, as `config.Load` does for `DEPLOY_DEBOUNCE` and `PAGE_CACHE_TTL`. `encoding/json` encodes a `Duration` as a nanosecond count, so a JSON field carries the unit in its name and type instead:

```go
type cachePolicy struct {
	MaxAgeSeconds int64 `json:"max_age_seconds"`
}
```

- Use `t.Equal(u)` to ask whether two `time.Time` values are the same instant. `==` also compares the location and the monotonic clock reading, so a value that went through the database or JSON compares unequal to the original.
- Keep times in UTC in storage and in comparisons; turn them into a reader's zone only when rendering.

## defer and closing things

- `defer` runs when the **function** returns, not at the end of a loop iteration. Deferring `Close` inside a loop keeps every file, response or `rows` open until the function ends — move the body into its own function:

```go
for _, path := range paths {
	if err := importFile(ctx, path); err != nil {
		return fmt.Errorf("import %s: %w", path, err)
	}
}

func importFile(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return parse(ctx, f)
}
```

- An HTTP response body must be closed even when you do not read it, or the connection is never released. Close it right after the error check, and read it to the end first (`io.Copy(io.Discard, resp.Body)`) when you want the connection back in the pool.
- Query results hold a database connection until closed; see the pgx section below.
- When writing a file, data can still be lost at `Close` (or at `Flush` for a buffered writer), so a plain `defer f.Close()` hides the failure. Report it through a named result:

```go
func saveUpload(path string, body []byte) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, f.Close())
	}()
	_, err = f.Write(body)
	return err
}
```

- Deferred calls evaluate their arguments immediately: `defer slog.Info("done", "took", time.Since(start))` measures nothing. Wrap it in a closure.

## Loop variables

Since Go 1.22, each iteration of a `for` loop gets a fresh copy of the loop variables, so a closure or goroutine started in the loop sees that iteration's value. The rule applies to modules whose `go.mod` says `go 1.22` or later. `api/go.mod` says `go 1.26.0`, so `v := v` copies are not needed here. Remove any you find; `go fix` *(Go 1.26+)* does it automatically.

## Zero values and JSON

- Aim for types that work when declared without initialization, the way `sync.Mutex` and `bytes.Buffer` do. When a type cannot work that way, give it a `New...` constructor and make methods on an unconstructed value fail loudly.
- `omitempty` drops false, 0, nil pointers and empty strings, slices and maps. It never drops a struct, so a zero `time.Time` is still written. Use `*time.Time` (the pattern in `auth` and `deploy`) or `omitzero` *(Go 1.24+)*, which drops any zero value.
- In a request struct, a field that may be left out and whose zero is meaningful is a pointer, so "not sent" (nil) and "sent as 0" differ. Scan nullable columns into pointers (`*string`, `*time.Time`). pgx returns an error when it scans `NULL` into a plain `string`. Keep `pgtype` values out of JSON structs; convert at the store boundary.
- Give every field of a request or response struct an explicit `json` tag. Without one the Go field name is the wire name, and renaming the field changes the API.
- When an unexpected field in a request body should be rejected rather than ignored, decode with a `json.Decoder` and call `DisallowUnknownFields` first.

## pgx: rows, nulls and transactions

- `pool.Query` returns `rows` that hold a connection until closed. `defer rows.Close()`, then check `rows.Err()` after the loop. Or use `pgx.CollectRows`, which does both.
- `QueryRow(...).Scan` returns `pgx.ErrNoRows` when nothing matched. Map it to the package's `ErrNotFound` with `errors.Is`.
- `Exec` on an `UPDATE` or `DELETE` that matched nothing returns no error. Check `tag.RowsAffected()` when the row must exist.
- Inside a transaction, use `tx` for every statement. A query on the pool runs outside the transaction and cannot see its uncommitted rows.
- Open transactions with `db.InTx` or `pgx.BeginFunc`, never `Begin` by hand: they roll back on every error path, a failed commit included, so no path can leak a transaction or skip an unchecked `Rollback`.
- Keep transactions to database work. An HTTP call inside cannot be rolled back and holds a connection and row locks while it waits. Queue the work with River's `InsertTx` in the same transaction instead, as the deploy notifier does.
- Lock the row you are about to change (`SELECT ... FOR UPDATE`) when the change depends on its current state. `content.Store.write` does this.
- Uniqueness belongs to the database. A lookup followed by an insert races: two requests can both find no row and both insert. Put a unique index on the column, let the second insert fail, and turn it into `ErrConflict` with `db.IsUniqueViolation`.

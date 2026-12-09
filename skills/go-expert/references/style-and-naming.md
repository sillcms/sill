# Style and naming: deep dive

`gofmt -s` decides layout, so nothing here is about spacing. What follows are the choices a formatter cannot make: names, declaration forms, control flow, signatures, package boundaries and comments. The background reading is Effective Go and the Go Code Review Comments wiki.

## Contents

- [Names](#names)
- [Declaring values](#declaring-values)
- [Control flow](#control-flow)
- [Signatures and receivers](#signatures-and-receivers)
- [Interfaces, embedding and assertions](#interfaces-embedding-and-assertions)
- [Packages, files and imports](#packages-files-and-imports)
- [Comments](#comments)
- [Linting](#linting)

## Names

| Element | Convention | Example |
|---------|------------|---------|
| Package | Short, lowercase, singular, no underscores | `menus`, `sitecache` — not `menu_utils`, `common` |
| Exported / unexported | `MixedCaps` / `mixedCaps` — never underscores | `ParseToken`, `retryCount` |
| Acronyms | One case throughout | `ID`, `URL`, `HTTPServer`, `entryID`, `xmlParser` — never `Id`, `Url`, `HttpServer` |
| Constants | `MixedCaps`, named by role not value | `DefaultTimeout`, not `DEFAULT_TIMEOUT` or `Timeout30s` |
| Receivers | 1–2 letters, the same on every method of the type | `func (s *Store)` — never `this`, `self` |
| Getters | No `Get` prefix; booleans read as questions; remote calls get a verb | `Slug()`, `IsPublished()`, `HasChildren()`, `FetchKeys(ctx)` |
| Interfaces | One-method interfaces: method + `-er` | `Reader`, `Notifier`; honour canonical names (`String()`, not `ToString()`) |
| Errors | Sentinels `ErrXxx`, types `XxxError` | `ErrNotFound`, `ValidationError` |
| Constructors | `New` when the package has one main type, otherwise `NewXxx`; `MustXxx` panics instead of returning an error | `content.NewStore(...)`, `http.NewRequest(...)`; `regexp.MustCompile` on constants at init |
| Enums | Type-prefixed constants, zero value = unknown | `StateUnknown` (0), `StateDraft`, `StatePublished` |
| Variables | Length proportional to scope; no type in the name | `i` in a 3-line loop; `scheduledEntries` at package level; `terms`, not `termSlice` |
| Tests | `TestXxx`, `TestType_Method`; `got`/`want` | `TestStore_Create` |

A caller always writes the package name in front of an exported name, so the name should not say it again: `content.Store`, not `content.ContentStore`; `config.Load`, not `config.LoadConfig`. Once a concept has a name in this codebase (an *entry*, a *term*, a *menu item*), use that word everywhere instead of introducing a synonym.

The predeclared identifiers (`len`, `new`, `error`, `string`, `any`, and since Go 1.21 `min`, `max` and `clear`) are not keywords, so a local variable can take one of those names. Don't: the original becomes unreachable in that scope, and the resulting compile error appears far from the declaration.

An unset field holds the zero value, so the first constant of an enum is what every forgotten field gets:

```go
type State int

const (
	StateUnknown State = iota // zero value: never a real state
	StateDraft
	StateScheduled
	StatePublished
)
```

An integer enum needs a `String` method (hand-written or from `stringer`) for logs and errors to show the name. Values read from JSON or a column are not checked against the constant list, so validate them where they enter. Most state in this repository is stored as text (`status = 'published'`), and new tables should do the same.

## Declaring values

- Short declarations (`:=`) suit a value you have in hand. Use `var` when the variable starts empty and fills up later, such as a `strings.Builder` or a counter.
- A declared but unassigned slice is nil, and `len`, `range` and `append` handle it fine. JSON is where the difference shows: `encoding/json` writes a nil slice as `null` and an allocated empty one as `[]`. When an API response documents an array, allocate it (`make([]Entry, 0, n)`). Check for "no items" with `len(s) == 0`; decoding `[]` gives a non-nil slice.
- Reading a nil map returns zero values, but assigning to one panics. Create maps with `make` (with a size hint when known) before the first write.
- Preallocate when the size is known: `make([]Entry, 0, len(rows))`. Don't guess large capacities "just in case".
- Name the fields in struct literals of types from other packages; `go vet` flags unkeyed ones, and positional values silently shift when a field is added.
- Constants that belong together go in one `const ( ... )` block, so the reader sees the full set at once.
- Duration rules (type, parsing, JSON form) are in [safety.md](safety.md#durations-and-instants).
- Data that leaves the process (JSON responses, River job args, MCP tool input) is described by its tags, not by Go field names. Give each field a tag and use `json:"-"` for anything secret. River keeps job args as JSON in the database, so a renamed args field no longer matches jobs already in the queue.

## Control flow

Deal with errors and special cases at the top and return, so the main path is the unindented one:

```go
func (s *Store) Publish(ctx context.Context, id uuid.UUID) (Entry, error) {
	e, err := s.Get(ctx, id)
	if err != nil {
		return Entry{}, fmt.Errorf("publish entry %s: %w", id, err)
	}
	if e.Status == "published" {
		return e, nil
	}
	if e.Title == "" {
		return Entry{}, ValidationError{Msg: "title is required", Field: "title"}
	}
	return s.setStatus(ctx, e, "published")
}
```

- When an `if` branch ends in `return`, `break`, `continue` or `panic`, the code after it needs no `else`.
- Declare a variable that only the condition needs inside the `if`: `if err := in.validate(); err != nil { ... }`.
- Several comparisons of one value read better as a `switch`; a `switch` with no tag replaces a chain of `else if`.
- Name a long condition before testing it: `canEdit := e.AuthorID == user.ID || user.Role == auth.RoleEditor`.
- To repeat something `n` times, `for range n` *(Go 1.22+)*; `for i := range n` when you need the index.
- Inside `for { select { ... } }` or a `switch` in a loop, a plain `break` ends only the `select` or `switch`, and the loop runs again. Leave the loop with `return` or with a label on the `for` and `break label`.

`:=` with a name that exists in an outer scope makes a second variable in the inner block. It compiles, and the outer one keeps its old value:

```go
func (s *Store) Get(ctx context.Context, id uuid.UUID, slow bool) (Entry, error) {
	if slow {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second) // new ctx, visible only in this block
		defer cancel()
		_ = ctx
	}
	return s.get(ctx, id) // the deadline is not applied
}
```

Declare the outer variables first and assign with `=` (`var cancel context.CancelFunc` then `ctx, cancel = context.WithTimeout(...)`). The same mistake with `err` leaves the function's `err` nil while the real error is dropped in the inner block.

## Signatures and receivers

- Order parameters as `ctx`, then what the call works on, then settings. Once a function needs more than a handful of values, or two neighbours of the same type that could be swapped by accident, take a struct. `content.ListFilter` is the model:

```go
type ListFilter struct {
	AuthorID *uuid.UUID
	Type     string
	Lang     string
	Status   string
	Limit    int
	Offset   int
}

func (s *Store) ListAll(ctx context.Context, f ListFilter) ([]Entry, error)
```

- The error is the last result. When it is non-nil, the other results are zero values and callers do not look at them.
- Name results only when that tells the reader something, such as two results of the same type (`(width, height int)`) or a deferred function that sets `err`. A bare `return` in a long function hides what is returned.
- Give a type pointer receivers if any method changes it, if it embeds a lock, or if copying it is expensive, and then use pointer receivers for all its methods.
- Strings, numbers, `time.Time` and small structs are cheap to copy, so pass them by value. A pointer is for sharing or mutation, not a speed trick.
- Reach for a type parameter when one function must work for several concrete types and `slices`, `maps` or `cmp` do not already have it. If the constraint would be a single ordinary interface, take that interface as a normal parameter instead. Version-specific generics features are in `modern-go`.
- Start every new name unexported. Exporting it later is easy; taking it back breaks callers.

## Interfaces, embedding and assertions

The rules on where interfaces live and how big they are sit in SKILL.md. Details:

- An interface value already refers to its data, so take `io.Reader`, not `*io.Reader`.
- The compiler error "does not implement ... (method X has pointer receiver)" means only the pointer type has that method. Pass the address (`&store`), not the value.
- A compile-time check, `var _ http.Handler = (*frontDoor)(nil)`, is useful only where no ordinary assignment would catch a missing method, for example a type that is only registered by name. Write it next to the type, never in a package imported just for the check.
- Embedding a type promotes all its exported methods. In an exported struct those methods become part of the API, and an embedded `sync.Mutex` hands `Lock` and `Unlock` to every caller; use a named field instead (`mu sync.Mutex`).
- Embedding is composition, not inheritance: when a method of the embedded type calls another method, it calls its own, never the outer type's version.
- A struct that embeds an interface satisfies it at compile time but panics at run time on any method it does not define. That is acceptable for a test fake that overrides the one method the test uses.

## Packages, files and imports

- A package name says what it is for, the way `redirects`, `menus` and `sitecache` do in `api/internal`. A grab-bag name such as `util` attracts unrelated code; put a helper in the package that needs it.
- Within a file, put a type before the functions that build and use it, and small private helpers after the code that calls them.
- `goimports` and the existing files use three blocks: the standard library, other modules, then `gocms/api/...`, each separated by a blank line. `gofmt` sorts inside a block but never moves an import between blocks.
- Alias an import only on collision (`mrand "math/rand/v2"`). Never dot-imports. Blank imports (`_ "time/tzdata"`) only in `main` or tests.
- `main` builds the dependencies and passes them down. Avoid package-level variables that change after start-up, and keep `init` for work that cannot fail and touches nothing outside the package: no I/O, environment reads, flags or goroutines.

## Comments

Follow [writing-comments](../../writing-comments/SKILL.md). In short:

- An exported name gets a doc comment that begins with that name and tells a caller what they need to know: the errors it returns, limits it applies, whether it expects to run in a transaction. A small unexported helper with a clear name needs none.
- Inline comments give a non-obvious why only. No narration, no history, no references to tasks, issues or reviews.
- Work left for later goes in a GitHub issue, not in a `TODO` comment.
- To retire an exported name, add a paragraph beginning `Deprecated:` to its doc comment and say what to use instead; `gopls` and staticcheck then warn at each call site.

## Linting

- `scripts/check.sh` runs `gofmt -s -l` and `go vet -p 1 ./...`. `go test` alone runs only a small vet subset.
- CI runs golangci-lint with `api/.golangci.yml` (the standard linters, `staticcheck` among them, plus `errorlint`) on the lines a pull request changes; see [security.md](security.md#dependencies-and-tooling). govet's `shadow` analyzer is not enabled, but it is useful for a local look at the `:=` trap.

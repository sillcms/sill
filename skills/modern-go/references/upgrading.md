# Moving `api/` to a newer Go

There are two different upgrades, and they carry different risk. A toolchain upgrade changes the
compiler and runtime that build and run the binary. A `go` line upgrade also changes what the
code may use and which GODEBUG defaults apply. Do them as separate pull requests.

## Contents

- [The files that move together](#the-files-that-move-together)
- [Toolchain patch releases](#toolchain-patch-releases)
- [Raising the `go` line](#raising-the-go-line)
- [GODEBUG](#godebug)
- [Dependencies](#dependencies)
- [Checks before the pull request](#checks-before-the-pull-request)
- [After the deploy](#after-the-deploy)

## The files that move together

| File | Line | Example for a move to Go 1.27 |
|---|---|---|
| `api/go.mod` | `go` | `go 1.27.0` |
| `api/go.mod` | `toolchain` | `toolchain go1.27.N` |
| `api/Dockerfile` | build stage `FROM` | `golang` image tag `1.27.N-alpine` |

CI reads the version from `api/go.mod` (`go-version-file`), and a local `go` older than the
`toolchain` line downloads the right one when `GOTOOLCHAIN` is `auto`, the default. Keep the
Dockerfile tag equal to the `toolchain` line so the shipped binary is built by the compiler CI
tested with.

## Toolchain patch releases

Patch releases (go1.26.11 to go1.26.12) carry security and bug fixes and keep the `go` line, so
the language and GODEBUG defaults do not change:

```bash
cd api
go get toolchain@go1.26.12
```

Then update the Dockerfile image tag to `1.26.12-alpine` and run the checks below. Take these
when they are released; the `govulncheck` step in CI reports standard-library vulnerabilities
fixed in a newer patch.

## Raising the `go` line

1. Read the release notes of every version you cross, linked from
   <https://go.dev/doc/devel/release>. Note the "Changes to the language", "Ports", "Tools" and
   "Minor changes to the library" sections, and every GODEBUG setting they mention.
2. Look for things pinned to old behaviour: `godebug` lines in go.mod, `//go:debug` comments,
   `GOEXPERIMENT` in scripts, Dockerfiles, CI and compose files. Today there are none.
3. Record a baseline on the old version: `scripts/check.sh` green, and benchmark numbers for any
   hot path you care about (see the go-performance skill), so a regression has something to be
   compared with on the same machine.
4. Move the line and the toolchain:

   ```bash
   cd api
   go get go@1.27.0 toolchain@go1.27.N
   go mod tidy
   ```

   `go mod edit -go=1.27.0 -toolchain=go1.27.N` does the same without resolving modules.
5. Update the Dockerfile tag.
6. Run `go fix -diff ./...`. The new toolchain may ship new modernizers; apply them in a
   follow-up pull request so the bump itself stays readable.

## GODEBUG

When the `go` line moves, the defaults of the GODEBUG settings tied to that release move with
it. Examples from past releases: one loop variable per iteration (1.22), timer channels that are
unbuffered and timers collected when unreferenced (1.23), `GOMAXPROCS` following the container
CPU limit (1.25). The full table is at <https://go.dev/doc/godebug>.

```bash
go list -f '{{.DefaultGODEBUG}}' ./cmd/server
```

prints the settings in which the binary differs from the toolchain's defaults. It is empty today.

If a new default breaks something and the fix cannot go in the same pull request, pin the old
value in go.mod and open an issue to remove it:

```
godebug (
	<setting>=<old value>
)
```

Pin the one setting that matters, not `default=go1.26`, which would keep every old default. A
pin is temporary. Go removes settings after a few releases, and a module that still pins a
removed setting to its old value stops building. Check that list in the release notes before
each bump.

## Dependencies

- A dependency whose own `go` line is newer than ours raises our line when we take it, through
  `go get`. Read the diff to go.mod: an unexpected `go` change is a reason to pick an older
  version of the dependency or to do the Go bump first, as its own change.
- Routine updates: `go get -u=patch ./...`, then `go mod tidy`. Minor and major updates one
  module at a time, after reading its changelog. Libraries that touch the database, HTTP,
  authentication or serialization (pgx, Fiber, River, goose) deserve the most care.
- `go mod why -m <module>` explains why a module is in the graph; `go mod verify` checks the
  downloaded copies against go.sum.
- A new dependency needs a one-line reason in the pull request (AGENTS.md).

## Checks before the pull request

From `api/` unless noted:

```bash
gofmt -s -l .                                       # prints nothing
go vet -p 1 ./...                                   # stdversion and the other default analyzers
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
docker build -t cms-api-check .                     # the Dockerfile tag resolves and builds
```

Then `scripts/check.sh` from the repository root. If a test fails only on the new version, read
the release notes for that package before changing the test: the test may have caught a
behaviour change that users will see too.

Re-run the benchmarks from step 3 on the new toolchain and compare with `benchstat`. Compare
old and new on the same machine; numbers from different machines measure the machines.

## After the deploy

- Watch memory, CPU, request latency and error rate for the first day. Runtime changes (garbage
  collector, scheduler, `GOMAXPROCS` under a container CPU limit) show up there, not in tests.
- Rolling back is a revert of the bump pull request; that is why the bump carries no other
  change.
- Remove any `godebug` pin as soon as its issue is fixed.

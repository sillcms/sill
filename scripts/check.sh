#!/usr/bin/env bash
# The repo's done check: Go format, vet, lint on changed lines and tests, web type checks (.ts and .astro) and tests, admin type check, build, tests and React Doctor, scripts type check and tests, TypeScript suppressions and assertions.
set -euo pipefail
cd "$(dirname "$0")/.."
# Each checkout gets its own test database, so agents working in parallel worktrees
# cannot truncate each other's tables.
if [ -z "${TEST_DATABASE_URL:-}" ]; then
  db="cms_test_$(pwd | cksum | cut -d' ' -f1)"
  docker exec go-laravel-postgres-1 psql -U cms -d cms -qc "CREATE DATABASE $db" >/dev/null 2>&1 || true
  export TEST_DATABASE_URL="postgres://cms:cms@localhost:5442/$db?sslmode=disable"
fi
(
  cd api
  unformatted=$(gofmt -s -l .)
  if [ -n "$unformatted" ]; then echo "gofmt needed: $unformatted"; exit 1; fi
  go vet -p 1 ./...
  # Same linter and version as CI, on the lines this branch changed since it left
  # origin/main: CI lints only a pull request's own lines, so warnings already on
  # main must not hide a new one here. In GitHub Actions the golangci-lint job
  # does this itself, without the base branch this checkout would need.
  if [ -z "${GITHUB_ACTIONS:-}" ]; then
    if base=$(git merge-base HEAD origin/main 2>/dev/null); then
      if ! git diff --quiet "$base" -- . || [ -n "$(git ls-files --others --exclude-standard -- .)" ]; then
        go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run --new-from-rev="$base" ./...
      fi
    else
      echo "check: changed-line lint skipped: no origin/main (run git fetch origin main)"
    fi
  fi
  # check.yml sets this for a pull request that changes only the admin.
  if [ -n "${GITHUB_ACTIONS:-}" ] && [ "${SKIP_GO_TESTS:-}" = true ]; then
    echo "check: Go tests skipped, the merge queue runs them"
  else
    ../scripts/go-test.sh
  fi
)
(
  cd web
  bun install --frozen-lockfile >/dev/null
  bun audit --audit-level=high
  ../scripts/gen-api-types.sh --check
  bun check --no-script -p tsconfig.json
  bunx astro check
  if ls src/**/*.test.ts >/dev/null 2>&1 || find src -name '*.test.ts' | grep -q .; then bun test; fi
)
(
  cd admin
  bun install --frozen-lockfile >/dev/null
  bun audit --audit-level=high
  bun run typecheck
  bun run build >/dev/null
  bun test --isolate
)
# Bun's built-in linter on the files this branch changed, reported but not yet
# enforced: main still has warnings that must be fixed or turned off first.
if [ -z "${GITHUB_ACTIONS:-}" ] && base=$(git merge-base HEAD origin/main 2>/dev/null); then
  for d in admin web; do
    (cd "$d" && bun lint --changed="$base") || echo "check: bun lint found problems in $d (not enforced yet)"
  done
fi
scripts/react-doctor.sh
scripts/ts-suppressions.sh
scripts/ts-casts.sh
# Every file in scripts/: `bun test --check` only reaches the tests and what they import.
bun check --no-script -p scripts
bun test --check ./scripts
echo "check: ok"

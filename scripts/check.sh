#!/usr/bin/env bash
# The repo's done check: Go format, vet and tests (one package at a time), web type checks (.ts and .astro) and tests, admin type check, build, tests and React Doctor, TypeScript suppressions and assertions.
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
  go test -p 1 -count=1 ./...
)
(
  cd web
  bun install --frozen-lockfile >/dev/null
  ../scripts/gen-api-types.sh --check
  bunx tsc --noEmit -p tsconfig.json
  bunx astro check
  if ls src/**/*.test.ts >/dev/null 2>&1 || find src -name '*.test.ts' | grep -q .; then bun test; fi
)
(
  cd admin
  bun install --frozen-lockfile >/dev/null
  bun run typecheck >/dev/null
  bun run build >/dev/null
  bun test --isolate
)
scripts/react-doctor.sh
scripts/ts-suppressions.sh
scripts/ts-casts.sh
bun test ./scripts
echo "check: ok"

#!/usr/bin/env bash
# The repo's done check: Go format, vet and tests (one package at a time), web type check and tests.
set -euo pipefail
cd "$(dirname "$0")/.."
export TEST_DATABASE_URL="${TEST_DATABASE_URL:-postgres://cms:cms@localhost:5442/cms_test?sslmode=disable}"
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
  bunx tsc --noEmit -p tsconfig.json
  if ls src/**/*.test.ts >/dev/null 2>&1 || find src -name '*.test.ts' | grep -q .; then bun test; fi
)
echo "check: ok"

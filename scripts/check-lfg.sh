#!/usr/bin/env bash
# Done check for the Laravel for Go spike in api-lfg/ (its own test database).
set -euo pipefail
cd "$(dirname "$0")/../api-lfg"
export TEST_DATABASE_URL="${LFG_TEST_DATABASE_URL:-postgres://cms:cms@localhost:5442/cms_lfg_test?sslmode=disable}"
unformatted=$(gofmt -s -l .)
if [ -n "$unformatted" ]; then echo "gofmt needed: $unformatted"; exit 1; fi
go vet -p 1 ./...
go test -p 1 -count=1 ./...
echo "check-lfg: ok"

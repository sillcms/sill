#!/usr/bin/env bash
# Runs the Go tests, several packages at once, each on a database of its own.
# TEST_PACKAGES sets how many; 1 runs them one at a time on TEST_DATABASE_URL.
set -euo pipefail
cd "$(dirname "$0")/../api"

packages=${TEST_PACKAGES:-}
if [ -z "$packages" ]; then
  if [ -n "${CI:-}" ]; then
    packages=4 # GitHub's runner has 4 cores.
  else
    packages=2
    # A machine with as many runnable processes as cores is busy already.
    cores=$(getconf _NPROCESSORS_ONLN)
    load=$(uptime | sed 's/.*load average[s]*: *//' | cut -d. -f1)
    if [ "$load" -ge "$cores" ]; then packages=1; fi
  fi
fi

one_at_a_time() { exec go test -p 1 -count=1 "$@" ./...; }
if [ "$packages" -le 1 ] || [ -z "${TEST_DATABASE_URL:-}" ]; then one_at_a_time "$@"; fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go build -o "$work/perpackage" ./internal/testdb/perpackage
# -clean also shows whether the other databases can be listed; creating one is
# tried by running a binary that does nothing.
if ! "$work/perpackage" -clean || ! "$work/perpackage" "$work" "$(command -v true)"; then
  echo "go-test: cannot create databases here, so testing one package at a time on TEST_DATABASE_URL" >&2
  rm -rf "$work"
  one_at_a_time "$@"
fi
trap '"$work/perpackage" -clean || true; rm -rf "$work"' EXIT

echo "go-test: $packages packages at once, each on its own database"
go test -p "$packages" -count=1 -exec "$work/perpackage $work" "$@" ./...

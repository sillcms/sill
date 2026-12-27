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
    load=$(LC_ALL=C uptime | sed 's/.*load average[s]*: *//' | cut -d. -f1)
    if [ "$load" -ge "$cores" ]; then packages=1; fi
  fi
fi

one_at_a_time() { exec go test -p 1 -count=1 "$@" ./...; }
if [ "$packages" -le 1 ] || [ -z "${TEST_DATABASE_URL:-}" ]; then one_at_a_time "$@"; fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# With a trap, bash waits for the running command before it exits, so the
# databases are not dropped under tests that are still running.
trap 'exit 130' INT
trap 'exit 143' TERM
go build -o "$work/perpackage" ./internal/testdb/perpackage
# Any error here ends the script; only the answer "no" changes how it tests.
may_create=$("$work/perpackage" -may-create)
if [ "$may_create" != yes ]; then
  echo "go-test: this database user may not create databases, so testing one package at a time on TEST_DATABASE_URL" >&2
  rm -rf "$work"
  one_at_a_time "$@"
fi
trap '"$work/perpackage" -clean || true; rm -rf "$work"' EXIT
"$work/perpackage" -clean

echo "go-test: $packages packages at once, each on its own database"
SECONDS=0
status=0
go test -p "$packages" -count=1 -exec "'$work/perpackage' '$work'" "$@" ./... || status=$?
# perpackage leaves a file running-N-PID, N being the test binaries alive as it started one.
most=$(find "$work" -maxdepth 1 -name 'running-*' | sed 's/.*running-\([0-9]*\)-.*/\1/' | sort -n | tail -n 1)
echo "go-test: up to ${most:-0} packages ran at once, Go tests took ${SECONDS}s"
exit "$status"

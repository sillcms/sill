#!/usr/bin/env bash
# usage: scripts/bench.sh <pkg> <BenchmarkName> baseline|compare; record and compare a Go benchmark
set -euo pipefail

usage() {
  echo "usage: scripts/bench.sh <pkg> <BenchmarkName> baseline|compare" >&2
}

if [ "$#" -ne 3 ]; then
  usage
  exit 2
fi

pkg="$1"
benchmark="$2"
mode="$3"

case "$pkg" in
  ./*) ;;
  *)
    usage
    exit 2
    ;;
esac
case "$benchmark" in
  ""|*[!A-Za-z0-9_]*)
    usage
    exit 2
    ;;
esac
case "$mode" in
  baseline|compare) ;;
  *)
    usage
    exit 2
    ;;
esac

cd "$(dirname "$0")/.."
repo=$(pwd)
key=$(printf '%s' "$repo|$pkg|$benchmark" | cksum | awk '{print $1}')
bench_dir="${TMPDIR:-/tmp}/sill-bench-$key"
mkdir -p "$bench_dir"

case "$mode" in
  baseline)
    out="$bench_dir/old.txt"
    ;;
  compare)
    out="$bench_dir/new.txt"
    if [ ! -f "$bench_dir/old.txt" ]; then
      echo "bench: no baseline for $pkg $benchmark; run baseline first" >&2
      exit 1
    fi
    ;;
esac

tmp_out="$out.next"
rm -f "$tmp_out"
if ! (
  cd api
  go test -p 1 -run '^$' -bench "^${benchmark}$" -benchmem -count 10 "$pkg"
) >"$tmp_out" 2>&1; then
  cat "$tmp_out" >&2
  echo "bench: go test failed for $pkg $benchmark" >&2
  exit 1
fi
if ! grep -q '^Benchmark' "$tmp_out"; then
  cat "$tmp_out" >&2
  echo "bench: no benchmark rows for $pkg $benchmark" >&2
  exit 1
fi
mv "$tmp_out" "$out"

if [ "$mode" = baseline ]; then
  rows=$(grep -c '^Benchmark' "$out" || true)
  printf 'bench: baseline ok rows=%s file=%s\n' "$rows" "$out"
  exit 0
fi

benchstat_pkg='golang.org/x/perf/cmd/benchstat@v0.0.0-20261117185222-4febdb082b2c'
raw="$bench_dir/benchstat.csv"
err="$bench_dir/benchstat.err"
if ! (
  cd "$bench_dir"
  go run "$benchstat_pkg" -format csv old.txt new.txt
) >"$raw" 2>"$err"; then
  cat "$raw" >&2
  cat "$err" >&2
  echo "bench: benchstat failed" >&2
  exit 1
fi

significant="$bench_dir/significant.csv"
awk -F, '
  $1 == "" && $3 == "CI" { unit = $2; next }
  $1 != "" && $1 != "geomean" && $6 ~ /^[-+][0-9]+([.][0-9]+)?%$/ && $7 ~ /^p=/ { print unit "," $0 }
' "$raw" >"$significant"
cat "$significant"
count=$(wc -l <"$significant" | tr -d ' ')
printf 'bench: compare significant=%s dir=%s\n' "$count" "$bench_dir"

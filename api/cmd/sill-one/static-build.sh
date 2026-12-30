#!/bin/sh
# Astro's prerender output must stay inside the web checkout so it can resolve
# node_modules; its asset rename then needs the final output on the same
# filesystem. Build there, then copy the finished tree into the data volume.
set -eu

final=${ASTRO_OUT_DIR:?ASTRO_OUT_DIR is required}
tmp=/opt/sill/web/.static-build-output
cleanup() {
	rm -rf "$tmp"
}
trap cleanup EXIT HUP INT TERM
rm -rf "$tmp"
mkdir -p "$tmp"
ASTRO_OUT_DIR=$tmp bun run build
mkdir -p "$final"
cp -a "$tmp/." "$final/"
rm -rf "$tmp"
trap - EXIT HUP INT TERM

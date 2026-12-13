#!/usr/bin/env bash
# usage: scripts/ts-casts.sh; fail on TypeScript assertions outside scripts/ts-casts-baseline.txt
set -euo pipefail
cd "$(dirname "$0")/.."
bun scripts/ts-casts.ts

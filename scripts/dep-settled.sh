#!/usr/bin/env bash
# usage: scripts/dep-settled.sh <pr-number> [owner/repo]; exit 0 only when every bump in a Dependabot PR is settled or fixes an open advisory
set -euo pipefail
exec bun "$(dirname "$0")/dep-settled.ts" "$@"

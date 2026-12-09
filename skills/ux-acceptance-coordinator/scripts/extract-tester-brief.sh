#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <journey-file>" >&2
  exit 2
fi

awk '
  /^## Tester brief[[:space:]]*$/ { found=1; in_brief=1; print; next }
  in_brief && /^## / { in_brief=0; exit }
  in_brief { print }
  END { if (!found) exit 1 }
' "$1"

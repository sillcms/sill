#!/usr/bin/env bash
# usage: scripts/react-doctor.sh; fail on React Doctor errors in admin/ that are new against origin/main (warnings print but pass)
set -euo pipefail
cd "$(dirname "$0")/.."

version=0.9.21
base=${REACT_DOCTOR_BASE:-origin/main}
# --no-score keeps code metadata off the score service; --no-supply-chain skips the Socket.dev lookup.
args=(admin --yes --no-score --no-supply-chain --blocking error)
# A shallow CI checkout has no origin/main; scan the whole admin instead, which is stricter.
if git rev-parse --verify -q "$base^{commit}" >/dev/null; then
  args+=(--scope changed --base "$base")
else
  echo "react-doctor: $base not found, scanning all of admin/" >&2
  args+=(--scope full)
fi
bunx "react-doctor@$version" "${args[@]}"

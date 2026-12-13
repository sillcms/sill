#!/usr/bin/env bash
# After an edit, reports a Go file that gofmt -s would change.
set -euo pipefail

file=$(jq -r '.tool_input.file_path // empty')
case "$file" in *.go) ;; *) exit 0 ;; esac
[ -f "$file" ] || exit 0

if ! out=$(gofmt -s -l "$file" 2>&1); then
  jq -n --arg r "gofmt failed on $file: $out" '{decision: "block", reason: $r}'
  exit 0
fi
if [ -n "$out" ]; then
  jq -n --arg r "$file is not gofmt -s formatted; run gofmt -s -w on it." '{decision: "block", reason: $r}'
fi

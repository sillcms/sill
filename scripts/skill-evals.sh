#!/usr/bin/env bash
# usage: scripts/skill-evals.sh [--runs N] [--skill name]... [--model m] [--max-turns N] [--out results.jsonl] [--check]; runs each skill's trigger evals through `claude -p` and prints pass rate, turns, tokens and cost per skill
set -euo pipefail
exec bun "$(dirname "$0")/skill-evals.ts" "$@"

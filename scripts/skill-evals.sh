#!/usr/bin/env bash
# usage: scripts/skill-evals.sh [--check | --yes] [--runs N] [--skill name]... [--model m] [--max-turns N] [--max-budget-usd D] [--timeout S] [--out results.jsonl] [--overwrite]; runs each skill's trigger evals through `claude -p` (paid, so only with --yes) and prints pass rate, turns, tokens and cost per skill
set -euo pipefail
exec bun "$(dirname "$0")/skill-evals.ts" "$@"

# Agent readiness baseline (#95)

Lane: Codex. Tool: [agent-readiness](https://github.com/itaides/agent-readiness) (`npx agent-readiness-cli`, MIT, run through `npx`; it is not added to `web/package.json`).

## Build

1. `scripts/agent-readiness.sh` (new): scans a running stack. Arguments: base URL (default `http://localhost:8080`) and a content path (default the newest published post, found through `/api/v1/public/entries?type=post`). Runs the CLI with `--preset content` plus `--include-llms-txt --include-agents-md`, writes JSON and markdown reports to `docs/agent-readiness/latest.{json,md}`, and prints the score.
2. `docs/agent-readiness/baseline.json`: the first report, committed. `scripts/agent-readiness.sh --gate` compares the latest run to the baseline and exits non-zero when any **scored** check that passed in the baseline no longer passes; informational checks never fail the gate. Keep the comparison in a small script (`scripts/agent-readiness-gate.ts`, run with `bun`) with a unit test.
3. `docs/agent-readiness/README.md`: how to run it against the compose stack (`docker compose --profile app up -d --build` plus a seeded post), what the baseline means, and a table mapping each failing scored check to the issue in epic #94 that fixes it.
4. Do not add the scan to `scripts/check.sh`: it needs a running stack and the network. Mention it as a separate step in `README.md`'s Development section (one line).

## Done when

The script runs against a local stack and writes reports, the baseline is committed with the failing checks mapped to issues, the gate test passes, and `scripts/check.sh` passes.

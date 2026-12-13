---
name: landing-branches
description: >-
  Land a finished task branch on main when other branches landed first. Resolve merge conflicts in
  this repo's shared files, then fix whatever the done check reports, without changing what either
  side meant. Use when `land` or `git merge main` reports conflicts, or when a branch that passed
  alone fails scripts/check.sh after merging. Do NOT use for initial implementation, ordinary review
  of a change (reviewing-changes), or reproducing an unrelated bug (triaging-bugs).
---

# Land a branch

Tasks in a wave branch from the same commit and touch a few shared files, so the second and later branches usually conflict. Resolve each conflict, make `scripts/check.sh` pass on the merged result, and keep both sides' intent.

Do not spawn sub-agents. Do not commit until the check passes.

## 1. Merge and read the result

```sh
scripts/land.sh
```

The script fetches and merges `origin/main`. When the merge conflicts it prints the conflicted files grouped by the table below and exits 1. Resolve those files, `git add` them and run the command again; with a merge open it checks for unmerged files and leftover conflict markers, then runs `scripts/check.sh`. Do not commit until it prints `land: check ok`.

## 2. Resolve by file

Both branches almost always added something; the answer is nearly always "keep both".

| File | Rule |
| --- | --- |
| `api/internal/testdb/testdb.go` `TRUNCATE` list | Keep every table from both sides, once each. The statement uses `CASCADE`, so order does not matter. |
| `api/internal/httpapi/httpapi.go` route registration and `Deps` | Keep every `register...Routes` call and every `Deps` field from both sides. |
| `errorHandler` `case` lines | Keep every case. If two map the same error type differently, stop and report; that is a design conflict. |
| `api/internal/auth` capabilities | Keep both constants and both role grants. |
| `README.md` and `docs/reference/api.md` route rows | Keep all rows; group them by resource, in the order the surrounding table uses. |
| Migrations | Never renumber or edit a merged migration. Two files with the same number is a spec mistake: stop and report. |
| `content` package shared helpers | Prefer `main`'s version of anything already landed (for example an exported `TagsForChange`) and adapt the branch's callers to it. |
| Anything else | Keep `main`'s bug fixes, keep the branch's feature, adapt the branch to `main`'s APIs. When unsure, prefer `main`: it has been reviewed. |

## 3. Make the check pass

When `scripts/land.sh` reports a check failure, read the log path in its summary line. For each failure:

1. Look at what the merge changed first (`git diff main...HEAD -- <file>`), not the whole package.
2. Make the smallest fix. Common causes: a function signature changed on `main` (`Store.Update` gained an editor argument), a table needs adding to `TRUNCATE`, two tests share a fixture name.
3. Never change what a test asserts to make it pass. If an assertion is wrong after the merge, say why in the report.
4. Spend at most a few minutes per failure before trying your best theory; rerun and iterate.

Do not fix tests that already fail on `main`; to check, run the failing test in a clean worktree of `main`.

## 4. Commit and report

Commit the merge with a message naming both sides. Report the files you resolved, how you resolved any non-mechanical conflict, what you fixed to make the check pass, and anything left that needs a decision.

---
name: writing-comments
description: >-
  How to write Go doc comments and inline // comments, and the few comments in Astro and TypeScript
  files, in this CMS. Use whenever you write or edit a comment, including comments added in passing
  while fixing a bug or building a feature. Do NOT use for README, guides, API reference docs, or
  other documentation (writing-cms-docs), or pull request descriptions (writing-prs).
---

# Write comments

Comments are read by a contributor months later, with none of your context: not this conversation, not the task spec, not the review, not the diff. They see only the repository as it is. Write for that reader.

Two rules follow:

1. **Never narrate history.** "Now", "previously", "no longer", "the new approach" mean nothing to someone reading the current code. Say how the code works, not how it got here. A `Deprecated:` paragraph is the exception, because it tells callers about the contract's future.
2. **Never address the reviewer.** "This correctly handles X" argues the change is right. That belongs in the report or pull request, not in the source.

## Three kinds, three jobs

| Kind | Where | Job | Contains |
| --- | --- | --- | --- |
| Package comment | `// Package x ...` above `package x`, in one file | Explanation | Why the package exists, the terms it defines, how its parts relate |
| Doc comment | directly above an exported declaration | Contract | What it returns or does, errors callers check for, invariants, surprising cases |
| Inline comment | `//` inside a function body | Rationale | Only what the code cannot say: a constraint, a workaround, coupling to code elsewhere |

Do not mix them. Implementation detail goes inside the body, not in the doc comment. The contract goes on the declaration, not scattered through the body.

## Doc comments

- Follow Go convention: start with the name and a full sentence (`// SetEntryTerms replaces ...`). `go doc` and editors show the first sentence alone.
- Describe what the caller gets, not a translation of the code. `// Compile compiles the template.` says nothing.
- Name the sentinel errors a caller is expected to check (`ErrNotFound`, `ErrConflict`, `ValidationError`).
- State caller-visible surprises: what happens on an empty result, which rows are skipped, that a call must run inside a transaction, that a value is clamped.
- Not every function needs one. Unexported helpers whose name and signature say enough get none.
- A package overview describes a lasting concept or boundary. Do not list the package's functions; that list goes stale.

## The deletion test

Before writing a comment, ask: does it say something the reader cannot get from the code? If a better name would carry it, rename instead. Comments that earn their place state an invariant, a reason, a link to code elsewhere that must change together, a workaround, or a surprising behavior of PostgreSQL, Fiber, River or Astro.

Apply the same test when editing: delete a comment that no longer passes it.

## Workarounds link their source

A comment explaining a workaround, a regression guard or surprising library behavior links the issue, pull request or upstream report that motivates it. Without the link, a reader cannot tell whether the workaround is still needed, and it looks like a mistake.

```go
// pgx returns jsonb with normalized spacing, so compare decoded values, not strings.
// https://github.com/itaides/go-cms/issues/<n>
```

## Banned

- Narrating the next line: `// increment the counter`.
- History: `// We now resolve X from Y instead of Z.` Write `// X resolves from Y because ...`.
- Reviewer-addressed justification: `// This properly handles the case from the bug report.`
- Restated names: `// GetUser gets the user.`
- Vague hedging: "some cases", "various reasons", "handles edge cases", "etc." Name them or drop the sentence.
- References to tasks, specs, reviews or wave numbers.
- Section banners (`// ---- helpers ----`). A file long enough to want one should be split.
- Emoji and `FIXME`. Use `// TODO: <what>` and link the GitHub issue that tracks it.

## Editing existing code

- Keep existing comments. If your change alters the behavior one describes, correct that sentence; do not replace hard-won context with generic text.
- A comment your change makes false gets fixed in the same diff. A stale comment is worse than none.
- Match the density of the surrounding file.

## Check before you finish

Re-read only the comments in your diff, apart from the code:

1. Does each one pass the deletion test?
2. Does any mention the conversation, the task, the change itself or a reviewer?
3. Does every workaround link its source?
4. Would someone without the diff understand it?

Fix or delete what fails. Deletion is the default: a missing comment costs less than a misleading one.

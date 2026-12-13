---
name: writing-prs
description: >-
  Write the title and description of a pull request for this repository, so a reviewer can see what
  changed, how, and how it is tested in under a minute. Use whenever you open a pull request, update
  its title or body, or write a delegate's landing summary. Do NOT use for repository documentation
  (writing-cms-docs) or code comments (writing-comments).
---

# Write a pull request

Describe the change, how it works and why it matters. Do not use the description as a log of what you did.

## Title

A plain sentence a person would write in a review queue: "Categories and tags for posts", "Reject /\\host redirect targets". No `feat:` or `fix(api):` prefixes, here or in commit messages.

End the title with the issue it closes: "Categories and tags for posts (#12)"; several issues: "(#90, #91)". The squash merge adds the pull request number after it, so the commit on `main` reads "Categories and tags for posts (#12) (#130)".

## Body

```md
## Changes

- <Behavior that is different now, and why it matters>
- <How it works, at the level a reviewer needs>

## Testing

- <Test added or changed, and what it covers>

## Docs

- <Docs updated, or why none are needed>

Closes #<issue>
(one `Closes #N` line per issue)
```

**Changes** covers behavior, approach and impact: what works that did not, new routes or migrations, cache tags a write now purges, anything a deployer must set. Leave out "added tests" (that goes under Testing) and process notes.

**Testing** lists test code: new test functions and what each would catch, and why any existing assertion changed. Do not write that tests pass or which commands you ran; CI shows that.

**Docs** says which of `README.md`, `docs/reference/`, `docs/guides/` or an ADR changed, or in one sentence why none needed to.

## Keep it short

One or two bullets per section is normal. A reviewer should read a typical body in under 30 seconds. Name the decision a reviewer must make, if there is one, in the first line of Changes.

## Before posting

- The title is a sentence, not a commit prefix, and ends with the issue number.
- Changes describes behavior, not activity.
- Testing lists test code, not test runs.
- Docs is explicit.
- Each issue the pull request finishes has its own `Closes #N` line.
- Merge only what [CONTRIBUTING.md](../../CONTRIBUTING.md) lets the author's agent merge; never approve or enable auto-merge.

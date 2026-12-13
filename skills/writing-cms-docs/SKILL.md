---
name: writing-cms-docs
description: >-
  Write, revise and review this CMS's documentation (README, AGENTS.md, ADRs, task specs, skills, API
  reference, deploy guides, release notes) for technical accuracy, useful structure and natural prose.
  Use when writing or editing documentation in this repository, and when asked to improve, audit,
  de-slop or humanize it. Do NOT use for code comments (writing-comments) or pull request titles and
  descriptions (writing-prs).
---

# Writing docs for the CMS

Produce documentation that helps a specific reader complete a task or understand a concrete part of the CMS. Treat factual accuracy, information design and sentence-level style as separate checks.

## Load the right context

1. Read `AGENTS.md` for repository rules.
2. Read [references/docs-practice.md](references/docs-practice.md) when creating or restructuring a page, changing a task path, reviewing accessibility or writing substantial examples.
3. Read [references/anti-slop.md](references/anti-slop.md) for prose-heavy revisions. A small factual correction does not need it.
4. Read nearby documents of the same kind (other ADRs in `docs/adr/`, other specs in `docs/specs/`, other skills in `skills/`) and keep their structure and terms.
5. Check every technical claim against the code, migrations, tests, `--help` output or configuration. Do not rely on memory when the repository can answer.

## Define the reader and outcome

State the outcome privately in one sentence: "After reading this, the reader can ..." Use it to decide what belongs.

| Document | Reader need | Default shape |
| --- | --- | --- |
| Task guide (deploy, setup) | Complete one practical task | Outcome, prerequisites, ordered steps, result |
| Concept or ADR | Understand or evaluate a decision | Context, decision, options, consequences |
| Reference (API, env vars) | Look up exact behavior | Syntax, parameters, defaults, errors, examples |
| Troubleshooting | Resolve a known failure | Exact symptom, cause, fix, verification |
| Task spec for an agent | Implement one change | Goal, constraints, files, interfaces, tests, done check |
| README or contributor guide | Start or contribute quickly | Purpose, fastest working path, common operations, links |
| Release notes | Decide whether a change affects them | Surface affected, observable effect, required action |

## Draft for the task

- Lead with the reader's outcome, not project history.
- Use the words readers search for in titles, headings and exact error messages.
- Use direct sentences and precise nouns. Repeat the established name for a concept; a synonym implies a second concept.
- Use imperative instructions for required actions. Put a condition before the action it governs.
- Keep prerequisites explicit. Prefer one realistic, working path over a menu of hypothetical choices.
- Introduce code samples with what they do, keep them consistent with the current API, and include defaults, errors and permissions when they affect success.
- Keep one canonical explanation (env vars live in README and `.env.example`; cache design lives in the ADR) and link to it.

## Anti-slop pass

After the content pass, check every changed paragraph against [references/anti-slop.md](references/anti-slop.md). For each sentence ask: is it stating information or staging a reveal; does it name the actor, behavior and consequence; does the reader need it; does it keep the source's meaning and uncertainty? Remove chatbot residue, promotion, manufactured drama, self-grading and process narration. Do not add invented anecdotes, numbers or guarantees to sound human.

## Review the whole document

Read the finished document in order. Check that headings work as table-of-contents labels in sentence case, the introduction matches what the page delivers, each step starts from the previous step's state, examples use the same names throughout, and every link, command and file path exists. Search the repository for the same feature and old terms, and fix contradictions.

## Verify

Run `git diff --check`. When a document quotes commands, run them. When it describes API behavior, check it against the handler and its test. Validate skill frontmatter and relative links when editing skills.

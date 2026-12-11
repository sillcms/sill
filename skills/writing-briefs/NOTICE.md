# Notice

Parts of this skill adapt material from pstack (directory `pstack` in the `cursor/plugins` repository on GitHub; MIT License, Copyright (c) 2026 Lauren Tan), from its `skills/poteto-mode` and `skills/principle-attack-the-premise` skills. Paths below are relative to `skills/poteto-mode` unless they start with `skills/`.

**Adapted** (rewritten, not copied):

- The rule that an agent copies a playbook's steps into its todo list word for word and keeps a step that does not apply in the list, marked with a reason (`playbooks/feature.md`). Here it is the `skip: <reason>` rule in `SKILL.md` and every template.
- Opening a brief with its goal, and a fresh agent for each fix round given the original brief and the prior report (`SKILL.md`, "Non-negotiables" and "Subagents"). Here in `templates/build.md`, `templates/fix-round.md` and `SKILL.md`.
- "The kickoff's bar is the whole bar", and blocking only for a failure at this head while a problem the base already has is reported in one line (`worker.md`). Here in `templates/build.md`, `templates/re-review.md` and the verdict rules of `skills/reviewing-changes`.
- Suspecting the shared premise after two fixes failed the same check (`skills/principle-attack-the-premise`). Here in step 3 of `templates/fix-round.md`.

**Written for this repository**: `scripts/brief.sh`, its test in `scripts/brief.test.ts`, the merge-request template and the rest of the template text.

## Upstream license

MIT License

Copyright (c) 2026 Lauren Tan

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

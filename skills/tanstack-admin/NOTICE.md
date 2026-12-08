# Notice

Parts of this skill adapt material from the agent skills shipped inside the TanStack Router npm packages (MIT License, Copyright (c) 2021-present Tanner Linsley), as installed in `admin/node_modules` on 2026-12-08:

| Package | Version | Skills read |
| --- | --- | --- |
| `@tanstack/router-core` | 1.172.0 | `router-core`, `data-loading`, `type-safety`, `not-found-and-errors`, `navigation`, `auth-and-guards`, `search-params`, `path-params`, `code-splitting` |
| `@tanstack/react-router` | 1.171.0 | `react-router`, `compositions/router-query` |
| `@tanstack/router-plugin` | 1.170.1 | `router-plugin` |

The `ssr` and `migrate-from-react-router` skills were not used: the admin is a client-only SPA.

**Adapted** (rewritten and trimmed, not copied): in `references/router.md`, the pathless-layout guard with a validated return path, the plain-function `validateSearch` and functional search updates, the `loaderDeps` rule, the `defaultPreloadStaleTime: 0` advice, the `useBlocker` resolver example, the note that route types are inferred and must not be cast, and the rule that `createFileRoute` paths are managed by the plugin; in `references/query.md`, the loader table (blocking `query()` with `staleTime: 'static'` versus fire-and-forget `query().catch(noop)`), taken from `compositions/router-query`.

**Written for this repository**: `SKILL.md`, `references/patterns.md`, and the rest of both references, including every code example (each type-checked against the versions above). TanStack Query ships no agent skill; the Query material was written from the TanStack Query v5 documentation (fetched through Context7 from `/tanstack/query`) and the type declarations of `@tanstack/query-core` 5.108.6. The documentation is not copied.

## Upstream license

MIT License

Copyright (c) 2021-present Tanner Linsley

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

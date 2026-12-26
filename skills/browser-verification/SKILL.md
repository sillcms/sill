---
name: browser-verification
description: >-
  Exercise the CMS's public site or admin app in a real browser, inspect rendered and accessible
  state, verify interactions and capture screenshots. Use for rendered, user-facing verification and
  evidence. Do NOT use for a mapped admin screen or the front door's cache and redirects when a
  verify-sill recipe covers it (verify-sill). Do NOT use for black-box editor journeys run by a separate
  tester (ux-acceptance-coordinator) or as a substitute for a deterministic regression test (triaging-bugs).
---

# Verify in a browser

Use whatever browser automation the session has: the Playwright-based `webapp-testing` skill for scripted checks, or a browser-control tool for interactive exploration. Load that tool's own instructions before relying on its syntax.

## Start the target

Run the stack the way the README describes: PostgreSQL, the API (admin API on `LISTEN_ADDR`, public front door on `SITE_LISTEN_ADDR`) and the Astro server behind it. Test the public site through the front door, not the Astro port, because the page cache, redirects and cache headers live in the front door. Record the exact URL and viewport.

## Verification loop

1. Open the page.
2. Take an accessibility snapshot and find controls by role and label.
3. Perform one user action.
4. Wait for the resulting state, then take a fresh snapshot; references go stale after navigation.
5. Check the observable result, console errors and the relevant network requests and response headers (`X-Cache`, `Cache-Control`, `ETag`).
6. Capture a screenshot when visual evidence helps establish the result.

## What to cover for site changes

- Both color schemes, and the theme chosen in Settings → Theme, or the one `SITE_THEME` sets while none is.
- A right-to-left language when layout or text direction is involved.
- Long titles, missing images and empty lists.
- The cached path: load a page twice and confirm the second response is a cache hit, then publish a change through the API and confirm the page updates without a rebuild.

## Evidence

Record the path tested, inputs, viewport, expected and actual results, and any console or request failures. For UI changes, capture before-and-after screenshots of every affected screen. Open each saved image before reporting success; a finished screenshot command does not prove the intended state was visible.

Browser exploration does not replace a regression test. When the task includes implementation, turn a confirmed defect into the narrowest automated test that can protect it.

# Phase 6: Verify the rendered site

Run the port against disposable, representative data. Compare every in-scope route and responsive state with its captured reference.

## Capture comparable results

Use the same viewport, content shape, scroll position, and interaction state for the reference and result. Exercise the result through the Go front door rather than treating the private Astro origin as the production surface. Inspect every screenshot for missing fonts, images, errors, and transient overlays.

Compare layout structure, widths, alignment, spacing, typography, colors, borders, imagery, navigation, focus and keyboard behavior, responsive changes, long and missing values, right-to-left layout when relevant, semantic headings, labels, console errors, and failed requests. Re-capture changed states after fixes and record deliberate deviations.

## Verify CMS behavior

Request a rendered page twice and confirm the second request is served from the page cache. Change or publish content that the page depends on, wait for the tag publisher, and confirm the next request renders fresh content. Check redirects through the front door. Verify a not-found route and any affected sitemap output.

Run focused unit tests for changed helpers. When the task's test policy allows it, run `scripts/check.sh` and an `OUTPUT=static` build for changes to route enumeration or build-time fetching. If local policy reserves builds for CI, report that verification as pending instead of claiming it ran.

## Recheck licensing

Inspect the actual theme license and bundled notices. Preserve required attribution and license text for redistributed code. List third-party fonts, icons, images, and demo content separately with their source, license, or substitution.

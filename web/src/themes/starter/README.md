# Starter theme

The default theme, used when `SITE_THEME` is empty or unknown.

## Styles

`Layout.astro` imports `layout.css` and `archive.astro` imports `archive.css`. Colors and fonts are custom properties from `tokens.ts`, served at `/theme/starter.css`. Keep styles in these files; inline `<style>` and `style` attributes fail `web/test/inline.test.ts`.

## Section styles

A theme can offer looks for page sections by exporting `sectionStyles` from its `index.ts`; editors pick one per section in the admin. A style may bring its own component, which draws the section's content but not its label: `Section.astro` renders the label above it. See [Page sections: section styles](../../../../docs/guides/page-sections.md#section-styles) for the declaration, the component props and the fallback when a theme drops a style. Spread `editable("heading")` from `web/src/lib/editable.ts` on the text a style component draws so the editor's live preview can find the field: `<h2 id={headingId} {...editable("heading")}>`. It adds nothing outside a live preview.

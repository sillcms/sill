# Page sections in themes

A page body can hold page sections: a hero, columns, cards, a call to action, an FAQ, a quote, a logo strip,
install commands and a comparison table. Their
fields are listed in the [API reference](../reference/api.md). This page is for people who write or change a theme.

## Editing sections

In the entry editor, **Add section** under the body adds one of the nine types with starter content and its own
anchor id. Each section is a card whose header bar has a drag handle, move up, move down, duplicate, collapse, settings
and delete. With the keyboard, focus the handle, press Space to lift the section, the arrow keys to move it and Space to
drop it; Escape or leaving the handle puts it back, and a screen reader hears each step. Duplicate gives the copy a new anchor id. Collapse is
stored with the section (`collapsed`) so it survives a reload; the site ignores it. Settings hold the style, background,
spacing, width, anchor id and **Hide on site**. Deleting a section that holds content asks first, and the toast's Undo
puts it back; a further delete replaces the toast. Going from three columns to two asks first when the third holds content. A user who may read the entry but not edit it sees the sections without these controls.

Every section has an optional **Label** field above its heading: the short line a design shows above the heading,
such as "Why Sill" or "How it works". It is saved as `label`, at most 80 characters, and is translated with the
section.

**Cards** and **FAQ** sections also take an **Intro** under the heading, up to two **Buttons** below the items, and a
**Badge** of at most 30 characters on each card or question, such as "New" or "Coming soon". A card with a link can
have a **Link label**, at most 80 characters: the link then shows under the card's text with those words, instead of on
the title.

The link of a button, card or logo can be a site path such as `/about/`, an `http(s)` address, or a `mailto:` or `tel:`
address. For a **Call us** button, enter `tel:` and the number, such as `tel:+1 555 0100`. The editor takes out the
spaces, because an address can't have any. The site leaves out an address with a backslash (`\`), and the field says so.

Each column of a **Columns** section holds the blocks the body editor adds: paragraphs, headings, quotes, lists and images.
Type `/` at the start of an empty block in the column, or use the block type dropdown above it. The arrow keys choose
from the list, Enter adds the block and Escape closes the list. After an image is added, edited or cancelled, the cursor is
back in the column. With an image selected, **Edit image** changes its address, alternative text and size, and Backspace
removes it. A column cannot hold another section. A video, table or other block that came from an import or the API shows
as a box and is saved back unchanged.

With the cursor in a list item of a column, the item kind dropdown marks it as a **Check** or a
**Caveat**. A numbered item keeps its number and shows the mark after it. A new item made with Enter keeps the kind.

A **Comparison table** card edits its columns and rows like cards: add, move and remove each with its own buttons.
One column may be marked **Highlighted**. Each row has a feature name, an optional note and one cell per column set
to Yes, No, Partial or Text; moving or removing a column moves or removes its cell in every row.

In the **Live preview**, a click on a section selects it: the page draws a ring with the section's name and the field
being edited, the section's card scrolls into view and the clicked field takes focus. The ring's menu moves the
section up or down, duplicates it, hides it on the site or deletes it, with the same result as the card's buttons. An
**Add section** line between sections opens the section types and inserts the chosen one at that place. Tab moves
between sections on the page, Enter selects one and moves focus into the form; Escape, in the page or in the form, clears the selection. To follow a link on the page, hold
Alt (Option) while clicking, or turn off **Edit** in the preview's bar. A user who may not edit the entry gets the
preview without any of this.

A change inside one section, such as its heading, redraws only that section: the page keeps its scroll position and
every other section. Moving, adding, deleting, hiding or showing a section, or changing a field outside the body such as
the title, reloads the preview, as does a redraw that fails.

The **Visual** button in the top bar switches the editor between the form and the visual view; each user's choice is
remembered in their browser. In Visual the live preview is the page you work on and the form beside it shows only the selected section's
fields. On a phone those fields open in a sheet from the bottom, which its close button or Escape dismisses. Both views
share one form, so switching keeps unsaved changes and the selected section.

In Visual, a click on a button or an image on the page opens a small popover beside it with the button's text and link,
or the image's alternative text. **Save** changes the entry as the same fields in the form do; Escape, **Cancel** or a
press outside closes it and changes nothing. Focus then goes back to the page. On a phone the popover fills the bottom
sheet. An image marked decorative takes no alternative text, so a click on it opens no popover.

In Visual, a click on any other marked text on the page (a heading, a label, a card title, an FAQ question) puts the
caret there and you type in place. The form's field changes with each keystroke, and typing in the form changes the page
the same way, before any redraw. Enter or Escape ends typing and keeps the text; in a multi-line field Enter starts a new line. A paste
inserts plain text, and a field with a length limit takes no more than that. Ctrl+Z (⌘Z on a Mac), or
**Undo** in the preview's bar (in a window at least 600 px wide), takes back everything typed since the click (or since the last undo or redo) in one step, both while you type and after Enter or
Escape; Ctrl+Shift+Z (⌘⇧Z), Ctrl+Y or **Redo** brings it back. The shortcut works with focus on the page or in the editor around
it. Pressed in one of the form's own fields, it undoes only that field's typing. The history is the body editor's, so a further undo takes
back the change to the body before that. The section is redrawn only after typing ends. Column text and FAQ answers are
edited in the form, and in a window narrower than 600 px so is all other text.

A collapsed card shows a small drawing of its section, made by the active theme from the entry's unsaved fields. The
drawings come from `/preview/TOKEN/sample/_draft/KEY/`, where `KEY` is the section's `_key`, under the same rules as the
picker's samples below. With no live preview open, the editor sends the draft for them only while a card is collapsed.
A user who may not use the live preview sees the cards without drawings.

**Add section**, from the form or from the page, opens a picker with every section type and every style the active
theme declares for it, each drawn by the theme from fixed sample text. The samples come from
`/preview/TOKEN/sample/TYPE/STYLE/`, served only for a live preview token that is still good; without permission to use
the live preview the picker lists the names only.

## How a section reaches the page

`web/src/components/PortableText.astro` renders a body. When it meets a block whose `_type` starts with `section`, it
hands it to `web/src/components/Section.astro`, which writes one `<section>` per block:

- The section is named by its heading (`aria-labelledby`); one without a heading has no name and is no landmark.
  Section headings are `<h2>` and card titles `<h3>`, or `<h2>` when the section has no heading, so a page keeps its
  single `<h1>` and skips no level.
- Cards and logos are lists (`<ul>`). The FAQ is native `<details>` and `<summary>`, with no script.
- A hero image loads with high priority; every other section image loads lazily.
- A comparison table is a `<table>` with `<th scope="col">` per column and `<th scope="row">` per row. Its
  `<caption>`, read by screen readers only, repeats the section's `<h2>`, which stays in view while the table scrolls. Yes, no and partial show an icon and carry the words "Yes", "No" or "Partial" for screen
  readers. The table scrolls sideways inside its own focusable wrapper (`role="region"`, named by the caption), so a
  narrow screen never scrolls the page. A comparison without rows renders nothing.
- A section's label renders as `<p class="cms-section-label">` just above its heading, trimmed onto one line. A
  theme reads it like any other field (`sectionLabel(block)` in `web/src/lib/sections.ts`).
- On cards and FAQ sections the intro is `<p class="cms-section-intro">`, a badge `<span class="cms-badge">` and the
  buttons `<p class="cms-section-actions">` after the items. A card's own link is `<a class="cms-card-link">`. A theme
  reads `block.intro`, `buttons(block)`, `badgeOf(item)` and `cardLinkLabel(card)`, the last three from
  `web/src/lib/sections.ts`.
- A list item marked as a check or a caveat gets `cms-item-check` or `cms-item-caveat` on its `<li>`, and a caveat
  starts with the word "Caveat:" for screen readers. A theme draws its icon with these classes; the stored field is
  `itemKind` on the text block, `check` or `caveat`.
- Column blocks render like body blocks. Imported HTML and nested sections in a column never render.
- A section marked hidden on the site renders nothing. The public API already leaves it out, so it is not in the page,
  the Markdown copy or search.
- An install section writes each command in `<pre><code>`, its label in a paragraph above it, one box after
  another. `web/src/scripts/copy-command.ts` adds a **Copy** button to each box, so with JavaScript off there is no
  button and the command is plain, selectable text. The button copies the command without a trailing newline, reads
  **Copied** for three seconds and announces it through a polite `role="status"` region; focus stays on it.
- A section type the site does not know renders nothing and is logged like an unknown block.

The same component renders the live site and `OUTPUT=static`, so a static export holds the same HTML.

## Settings become class names

Section settings never become CSS values. Each maps to one class from a fixed list:

| Setting | Classes |
|---|---|
| `background` | `cms-section-bg-default`, `-muted`, `-accent`, `-dark` |
| `spacing` | `cms-section-space-none`, `-small`, `-medium`, `-large` |
| `width` | `cms-section-width-narrow`, `-normal`, `-wide`, `-full` |
| hero `alignment` | `cms-hero-align-left`, `-center`, `-right` |
| CTA `style: accent` | `cms-cta-accent` |

A value outside the list falls back to the first default (`default`, `medium`, `normal`, `left`). `anchorId` becomes
the section's `id`.

## Styling sections in a theme

`web/src/components/sections.css` holds the shared layout and draws every color from the theme tokens
(`--color-bg`, `--color-surface`, `--color-text`, `--color-accent`, `--color-on-accent`, `--color-border`), so a theme
with its own tokens already gets its own look. Colored backgrounds use the token pairs the token tests hold to WCAG
AA; `dark` uses the light scheme's text and background colors, so it stays dark in both schemes.

Columns, cards and the hero use CSS grid with container queries on the section, not viewport breakpoints, so a
section fits whatever column the theme puts it in.

For anything beyond the tokens, add `sections.css` beside the theme's `singular.astro`, import it there, and scope
every rule to the theme, since a build bundles every theme's CSS:

```css
:where(html[data-theme="mytheme"]) {
  .cms-card {
    border-radius: 0;
  }
}
```

Keep it a `.css` file: `web/test/inline.test.ts` fails on a `<style>` element or a `style` attribute.

## Section styles

A theme can draw one section type in several ways, for example cards as a diagram, a terminal or a tile grid. It
declares each look in its module (`web/src/themes/<theme>/index.ts`) as `sectionStyles`, by section type:

```ts
import type { SectionStyles } from "../../lib/sections";
import DiagramCards from "./DiagramCards.astro";

export const sectionStyles: SectionStyles = {
  sectionCards: [
    { key: "diagram", label: "Diagram", description: "The cards as steps joined by arrows.", component: DiagramCards },
    { key: "tiles", label: "Tiles", description: "Square tiles with the image as background." },
  ],
};
```

A key is 1 to 40 lowercase letters, digits or `-`. Sill's own themes declare none.

In the editor, a section's settings show a **Style** dropdown with **Default** and the active theme's styles for that
type, each with its description. The choice is stored as `settings.style`. The admin reads the list from
`GET /api/v1/admin/section-styles`; the API gets it from the renderer's `/section-styles.json`, since the
looks are declared in the site's code. After a save in Settings → Theme the list is that of the new theme.

`Section.astro` looks the section's style up in the active theme's `sectionStyles` for the section's type:

- **Declared, with a `component`:** the section keeps its `<section>`, id and classes, adds
  `cms-section-style-<key>`, and the component draws what is inside it. It receives `block`, `id`, `headingId` and
  `styleKey`; put `id={headingId}` on its `<h2>`, which names the section.
  The wrapper draws the section's label above the component, so the component does not render it.
- **Declared, without a component:** Sill's default rendering, plus the `cms-section-style-<key>` class for the
  theme's `sections.css` to style.
- **Not declared** (the theme dropped it, or the site switched themes): the default look, with no error. The API
  still accepts the stored key, and the admin shows it as **Not in this theme** until an editor picks another.

A page is purged when an image it shows changes or is deleted only if the image is in a field the default rendering
draws: `image` on a hero or a card, `photo` on a quote, a logo's `src`, or an image block in a column. A component that draws an image from any other
field gets no cache tag for it, so the page keeps the old image until it expires or is purged for another reason.

### Marks for the live preview

In the editor's live preview (a preview token that starts with `lp_`), each `<section>` gets
`data-sill-section="<the block's _key>"` and `data-sill-type="<the block's _type>"`, and each text element and image `Section.astro`
draws gets `data-sill-field` with the field's path inside the section: `label`, `heading`, `cards.1.title`,
`rows.0.cells.2.text`. An image gets the path of its alternative text: `image.alt`, `photo.alt`, `cards.1.image.alt`,
`logos.0.alt`. A field the editor shows as a multi-line box also gets `data-sill-multiline="true"`. Public pages,
static builds and share links carry none of these attributes.

A style component marks the text it draws with `editable()` from `web/src/lib/editable.ts`. It returns the attributes
in a live preview and `{}` everywhere else, so spread it on every render:

```astro
---
import { editable } from "../../lib/editable";
import { objects, text, type SectionStyleProps } from "../../lib/sections";

type Props = SectionStyleProps;
const { block, headingId, styleKey } = Astro.props;
---
<h2 id={headingId} {...editable("heading")}>{text(block.heading)}</h2>
<ol class="diagram" data-style={styleKey}>
  {objects(block.cards).map((card, i) => <li {...editable(`cards.${i}.text`, { multiline: true })}>{text(card.text)}</li>)}
</ol>
```

`editable()` reads a flag the renderer sets for the request, so a component needs no extra prop.

Scripts a theme loads run in the live preview too and are trusted there: they can change the editable text and the page's edit layer, so load only scripts you would trust with the entry being edited.

The preview's edit layer reads these marks. A message naming a field the section does not have (a
path the editor's form has no field for, or an item past the end) changes nothing: the form keeps its focus and the
page keeps its selection.

Typing on the page uses the same marks. The element with the mark becomes editable (or the link in it, when the link holds
all of its text), and the edit layer sends its plain text to the form. Keep the field's text alone in the marked element: markup
your component puts inside it is gone while an editor types and comes back with the redraw. Enter adds a line only in an element with
`data-sill-multiline`. Ctrl+Z and Ctrl+Y (⌘Z and ⌘⇧Z) on the page act on the entry's body, except in an `input`, a `textarea` or an
editable element of your own.

To redraw one section, the edit layer fetches `/preview/<token>/section/<_key>/`, which draws that section of the
draft with `Section.astro` and the active theme, marks included. It answers only for an `lp_` token whose draft is
still live, with `Cache-Control: private, no-store`, and 404 for a key the draft has no visible section for. It also
answers 404 for a section whose `id` would come from its place in the body (no anchor, and a key with no letters, digits,
`_` or `-`), because a theme that splits the body with `idPrefix` numbers that place differently; the page then reloads.

## Markdown and structured data

The Markdown copy writes each visible section in order as plain Markdown: its label as a paragraph, headings for section headings and card
titles, intros, badges in parentheses after the title or question, `✓` or "Caveat:" before a marked list item, links for
buttons, a `###` heading per FAQ question followed by its answer, a block quote with the name and
role, a list of logo names, each install command as a fenced code block under its label, and a Markdown table per
comparison table, rows and columns in the page's order.

The page's JSON-LD gets one `FAQPage` node holding every question and answer from its visible FAQ sections.

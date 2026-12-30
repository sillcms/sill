# Entries list

The entries list shows posts and pages in the admin. This page covers choosing its columns, saving a set of filters as a named view that you can reopen, share or open by default, seeing what links to an entry, and moving entries as Markdown files.

## Choose columns

On a screen at least 768 px wide, **View** opens the list's sort, columns, rows per page and **Compact rows** settings. **Name** is always shown. The other columns are Stage, Author, Revision note, Updated by, Updated, Tags, Categories, Language and Publish date; the first five are on until you change them.

Turn a column on or off with its switch. To reorder columns, drag one or use its up and down arrows.

Your column choice is saved to your account, separately for all entries, posts and pages. **Rows per page** and **Compact rows** are saved in the browser instead.

## Save and reopen a view

The button beside the filters reads **All entries**, or the name of the open view.

1. Set the search, filters, sort and columns you want.
2. Open the button's menu and choose **Save view…**.
3. Enter a name of at most 80 characters and choose **Save view**.

A view stores the content type, search, stage, author, category, tag, sort and columns. It stores a language only when the list's address has one (`lang=<code>`); otherwise the view lists entries in the language chosen in the top bar.

To reopen a view, choose it under **My views** or **Shared views**. Its id is in the address as `?view=<id>`, so you can bookmark or copy the address. A personal view's address opens only for its owner.

**All entries** leaves the view and clears the filters it stored.

## Change a view

Changing the search, a filter, the sort or **Rows per page** while a view is open adds `(edited)` to its name on the button. The stored view does not change until you choose **Overwrite “\<name\>” with these**, which stores the current filters, sort and columns.

A view saved in the admin always stores columns, so column changes made while it is open are temporary and are not saved to your account. They do not add `(edited)`. **Overwrite** keeps them in the view.

**Rename…** changes only the name. **Delete…** asks for confirmation and leaves the entries as they are.

## Open a view by default

With a view open, choose **Open this view first** to make it your default. The menu then marks it **Default**. The default opens when you go to `/entries` with no filters in the address. The **Posts** and **Pages** links in the sidebar set a content type, so they open without it.

Choose **Stop opening this view first** to clear the default. Deleting a shared view clears it for everyone who had it as their default.

## Share a view

Administrators can choose **Share with everyone** when they save a view. Everyone who can read entries can then open it and make it their default. A view stays personal or shared: to share a personal view, open it and save it again with **Share with everyone**.

| Action | Contributor, author, editor | Administrator |
| --- | --- | --- |
| Choose columns, set a default view | Yes | Yes |
| Save, overwrite, rename and delete your own views | Yes | Yes |
| Open a shared view | Yes | Yes |
| Save, overwrite, rename and delete shared views | No | Yes |

The admin never lists another user's personal views, not even for administrators. An administrator who [views the admin as that user](admin.md#view-the-admin-as-another-user) does see them. A user can have at most 50 personal views, and the site at most 100 shared views.

## See where a link leads

In the editor, rest the pointer on a link in the text, or move the cursor into it. On a phone, tap it. A card opens with the title, status and address of the entry the link leads to, also through one redirect.

- **No entry at this address** means that visitors get "not found", unless the address is a list, a category or tag page, a file or a redirect.
- A link to another site shows its address only. Sill never opens the other site.
- For an entry you may not open, the card doesn't show the title.

The card also works for a link you haven't saved yet. It closes when you type, press Escape or press the card, and when you leave the link.

## Correct a link that won't work

Some addresses can't be used on the site, such as `https://example.com/100%` or one with a space in it. Visitors then get the text without the link. The entry still saves.

The editor lists these links above the text, with the words of the link and its address. The list covers links you paste and links that were already in the entry, also in the columns and answers of a page section. When the list is out of view, a message says so, and **Show** goes there.

1. Choose a link in the list. The editor selects it in the text and opens **Link** with its address.
2. Correct the address and press **Apply**. To keep the text without a link, empty the field first.

The link leaves the list when its address works. If the link is in a collapsed section, the editor goes to the section's card: expand it, then choose the link again.

The editor takes some links out when the entry opens, such as one with a backslash or one that starts with `javascript:`. The list names those too, until you correct them or leave the entry.

A link address can have at most 2,048 characters. This covers links in text, buttons and page sections, and URL custom fields. When an entry already holds a longer address, you can save the entry while that address stays unchanged; a new or replacement address over the limit is refused. `sill entries import` keeps longer addresses as they are. Import Markdown, duplicating an entry, creating a translation and restoring a revision follow the limit. A writer who may not use admin-only fields is not held to it for those fields when restoring a revision.

## See what links to an entry

In the editor, **Referenced by** under the entry's details counts the entries and menus that link to the entry. Open it to see them by name. It counts links in text, buttons, page sections, and reference and URL fields. A link by path or by the site's full address counts, and so does one that a single redirect sends to the entry. A link that is only in an entry's unpublished changes says so. Links from entries in the trash don't count.

**Move to trash** in the editor, in a row's actions menu and in the bulk bar asks first, and names what links to the entries you are about to remove. When you remove several entries and more than 100 entries and menus link to one of them, it checks the first 100 against your selection and says so. You can restore an entry for 30 days.

You see the names of entries and menus you may open, and only the number of the others. After the upgrade that adds this, Sill goes through the entries saved before it in the background. Until that is done, both places say that more may link here.

## Move entries as Markdown files

- **Download one entry.** Open the row's actions menu and choose **Download as Markdown**. For a published entry with unpublished changes, the file holds the changed version.
- **Download several.** Select them and choose **Export selected** to get a zip with one file per entry. Selecting rows needs a screen at least 768 px wide. The entries of one zip may be 32 MB together before compression, and you can make 6 zips a minute. One export of yours runs at a time, a zip or a single entry.
- **Import a file.** Choose **Import Markdown** and pick a `.md` file of at most 1 MB. Sill creates a draft in your name and opens it. A message lists what the draft lacks or holds in another form. A paragraph may have at most 1,000 formatting marks, such as `*` and `[`, and 5,000 lines; a long row of `*` or `_` counts as one mark for every ten characters. A file with very much formatting is refused too, and so is one that names a long address for very many links or images: split the paragraphs or the file, or use shorter addresses. One import of yours runs at a time. Importing needs the right to create entries.

The file starts with YAML front matter:

```markdown
---
title: Winter trip
slug: winter-trip
lang: en
type: post
excerpt: What to pack.
seo:
  title: Winter trip packing list
  description: Clothes and tools for a week of snow.
fields:
  distance: 12
---

## What to pack

- A **warm** coat
```

An import requires only `title`. Without the other keys, the type is `post`, the language is the site's default and the slug comes from the title — letters of every script are kept, so a Hebrew or Arabic title gives an address in its own script. Without a usable title, the slug comes from the file name. When the slug is taken, the draft's slug ends in `-copy`, `-copy-2` and so on. An import never changes an existing entry.

`fields` holds the [custom fields](content-types.md) of the type. `admin_only_fields` names those that the exporting site shows only in the admin; an import refuses the file when this site would make one of them public. An optional field that must be unique is left out when another entry has its value. The file does not hold the entry's focus keyword.

### What the body keeps

Paragraphs with bold, italic, inline code and links, headings, lists, quotes, code blocks, images and horizontal rules are written as Markdown. Underlined text uses `<u>`. Any other block, such as a page section or a video, is written as an HTML comment that starts with `<!-- sill:block` and holds the block's JSON. So is a text whose links have more than 2 MB of addresses together with the texts before it, which only an entry saved before Sill had that limit can have. A text is written that way too when it and the texts before it have more formatting than an import reads from one file, or when a zip has very much of it. Leave these comments as they are: an import turns each one back into the same block, after the checks a save in the editor makes.

An import changes Markdown that Sill has no block for:

| In the file | In the draft |
| --- | --- |
| `#` heading | Heading 2, because the entry's title is the page's heading 1 |
| `#####` and `######` headings | Heading 4 |
| Image that is not in the media library | Link to the image |
| Link to anything but `https://`, `http://`, `mailto:`, `tel:` or an address on the site | Its text |
| Block of HTML | A block kept for you to rewrite, which the site does not show |
| HTML tag inside a paragraph | Its text, except for tags such as `<strong>`, `<em>` and `<u>`, which become formatting |
| Table | Plain text |

The file does not hold the cover image, categories, tags, author, status, dates or the other SEO settings, and image files are not in it. To move a whole site, use the exports under **Tools**.

## API

The routes and the capabilities they need are in the [API reference](../reference/api.md).

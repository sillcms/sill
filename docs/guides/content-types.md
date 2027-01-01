# Define a content type

Content types and their custom fields are declared in Go, one file per type in `api/internal/model/types/`. The API checks
the declarations when it starts and serves them, read-only, at `GET /api/v1/admin/content-model`. A change to the model is
a code change: no screen, route or table edits it.

An entry of a declared type stores its custom field values and returns them as `fields` in the admin API. The admin lists
the type in its sidebar, shows the fields in the entry editor and can show and sort them in the entry list; see
[What editors see](#what-editors-see). Once the entry is published, visitors can read these values on the site and in the
public API, except those of a field marked `AdminOnly()`; see [On the public site](#on-the-public-site).

Taxonomies besides category and tag are declared the same way; see [Add a taxonomy](#add-a-taxonomy).

## Add a type

1. Create a file for the type, such as `api/internal/model/types/event.go`:

   ```go
   package types

   import "gocms/api/internal/model"

   var event = model.Type{
   	Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar",
   	Drafts: true, Revisions: true, Preview: true, Search: true, SEO: true,
   	URLPattern:  "/events/{slug}",
   	ListColumns: []string{"title", "venue", "starts_on"},
   	Fields: []model.Field{
   		model.Text("venue").Required().MaxLength(120),
   		model.Date("starts_on").Required().Sortable(),
   		model.Select("format",
   			model.Option{Value: "in_person", Label: "In person"},
   			model.Option{Value: "online", Label: "Online"},
   		).Default("in_person"),
   	},
   }
   ```

2. Add it to the list in `api/internal/model/types/types.go`:

   ```go
   return []model.Type{post, page, event}
   ```

3. Check the declaration. The test fails with the type and field of every problem:

   ```sh
   cd api && go test ./internal/model/...
   ```

   It also asks for a new lock file; see [When the model changes](#when-the-model-changes).

4. Record the new model:

   ```sh
   go run ./cmd/sill model lock
   ```

   Commit the two files it writes with your change: the snapshot `api/internal/model/model.lock.json` and the theme helpers
   in `web/src/lib/declared-fields.ts`.

5. Build and restart the API. The manifest lists the type:

   ```sh
   printf 'Authorization: Bearer %s\n' "$CMS_TOKEN" |
     curl -H @- http://localhost:8795/api/v1/admin/content-model
   unset CMS_TOKEN
   ```

The API runs the same check at start-up and exits when a declaration is wrong, for example with
`type "event": field "slug": the key is reserved`.

## Type options

| Option | Meaning |
| --- | --- |
| `Key` | The type's name in the API. See [Keys](#keys) |
| `Label`, `Singular`, `Plural` | The name in navigation ("Events") and the words used in a sentence ("event", "events"). All three are needed |
| `Icon` | A [Lucide](https://lucide.dev/icons/) icon name in kebab case |
| `Drafts`, `Revisions`, `Preview`, `Search`, `SEO` | Switches, off unless set |
| `URLPattern` | An entry's path without its language prefix: lower-case segments ending in `/{slug}`. Two types cannot share one, and one cannot be under `page/` of another type's list. Leave it out for a type without pages of its own |
| `ListColumns` | The columns the entry list shows until someone chooses others, in order: `title`, `stage`, `author`, `note`, `by`, `updated`, `tags`, `categories`, `lang`, `published`, or the type's own field keys. At least one. The title always shows, first |
| `Fields` | Custom fields, in form order |

Every type also has the fields all entries share: title, slug, body, excerpt, cover and SEO. They are not declared.

## On the public site

A type's `URLPattern` decides where its entries live. `/events/{slug}` gives every published event a page such as
`/events/meetup/` and gives the type a list page at `/events/`, the pattern without `/{slug}` (unless the pattern is just
`/{slug}`, which has no list page). A type whose `URLPattern` is empty has no pages: its entries are in the public API
but not on the site, so they are also left out of the sitemap, the feeds, llms.txt and the Markdown copies. When the home
page chosen in the settings is such an entry, the site shows the page with the slug `home` instead, as it does when the
chosen entry is not published. When a language has neither a chosen homepage nor the page with the slug `home`, its root shows
the first page of its posts instead, as long as the `post` type has a list page.

The model check refuses a pattern under a path the server owns, such as `/api/` or `/media/`, and two types cannot share a
pattern. It also refuses one where another type's list has its later pages: `/events/page/{slug}` beside `/events/{slug}`,
since `/events/page/2/` is the second page of the event list.

A page cannot take the address of a type's list page, and a language cannot take the first part of a type's pattern as its
URL prefix. Neither is checked when a new type arrives, so look for a page with that slug (`events`) or a language with
that prefix before you deploy the type. Keep `/blog/{slug}` for posts and `/{slug}` for pages: the WordPress import
expects them.

The public site serves only published entries. A draft, scheduled, private or trashed entry is never on a page, in a
feed, the sitemap, llms.txt, a Markdown copy or the public API, whatever its type. Changing a published entry's slug
redirects its old address to the new one, for a custom type's pattern as for posts and pages. Changing a type's pattern
does not: add a [redirect with a pattern](../reference/api.md#redirect-rules) from the old addresses. A CDN that purges by
URL without `CDN_PURGE_ALL_URL` keeps its copies of the old addresses, so clear it by hand after you change or remove a
pattern.

The public API and the site show only the fields a visitor may read: a field marked `AdminOnly()` is left out of the
public manifest, the public entry's `fields`, the rendered page, its Markdown copy, llms-full.txt and every error text.
The public manifest is `GET /api/public/v1/content-model`, the same shape as the admin's minus the admin-only fields and
the `Help` texts, with a `model_hash` of what it shows; the site reads it when it renders. When the API starts with a changed
model, it publishes the whole site once: cached pages are purged and a static site is rebuilt, so none keeps a field that
is admin-only now.

Public search finds the entries of a type that has `Search` on and a `URLPattern`. A result links to a page, so a type
without pages is not searched.

### In a theme

The bundled themes render every type the same way: the entry's body, then its public custom fields as a definition
list, each with its label and a formatted value. A boolean shows as Yes or No, an option as its label, and a date in the
entry's language. A time is shown in UTC, because every visitor gets the same cached page. A field without a value is left
out, and so are media and reference fields: their values are ids.

A theme that wants its own look for a type adds a template named `single-<type>.astro` or `archive-<type>.astro` (or
`single-<type>-<slug>.astro` for one entry) beside its `singular.astro` and `archive.astro`. The lookup uses it for
entries and lists of that type and falls back to the theme's default for every other, so a type works with no theme
work. Templates receive the entry (or list), the content model and the type's own definition as `typeDef`.

`sill model lock` writes `declaredFields` in `web/src/lib/declared-fields.ts`, with one function per type that has public
fields. It returns the entry's values by field key, each with the TypeScript type of its kind, or `undefined` when the
entry has none. This `single-event.astro` shows the venue of an event that has one:

```astro
---
import { declaredFields } from "../../lib/declared-fields";
import type { EntryProps } from "..";

type Props = EntryProps;
const { entry, typeDef } = Astro.props;
const { venue } = declaredFields.event(entry, typeDef);
---
<h1>{entry.title}</h1>
{venue && <p>{venue}</p>}
```

`web/src/components/EntryFields.astro` renders the default field list. Both leave out admin-only fields, which the public
API does not send either.

## Field kinds

| Constructor | Value | Options of its own |
| --- | --- | --- |
| `model.Text(key)` | One line of text | `Default`, `MinLength`, `MaxLength`, `Pattern` |
| `model.Textarea(key)` | Text over several lines | as `Text` |
| `model.URL(key)` | An absolute http or https address | as `Text` |
| `model.Email(key)` | One email address | as `Text` |
| `model.Number(key)` | An integer or decimal number | `Default`, `Min`, `Max` |
| `model.Boolean(key)` | Yes or no | `Default` |
| `model.Date(key)` | A day, `2027-01-31` | `Default` |
| `model.DateTime(key)` | A time in RFC 3339 form, `2027-01-31T09:00:00Z` | `Default` |
| `model.Select(key, options...)` | One of the options | `Default` |
| `model.Multiselect(key, options...)` | Any number of the options | `Default`, `MinItems`, `MaxItems` |
| `model.Media(key)` | One item from the media library | `AllowedMIMETypes`, such as `"image/*"` or `"application/pdf"` |
| `model.Reference(key, targetType)` | One entry of the target type | none |
| `model.References(key, targetType)` | Several entries of the target type | `MinItems`, `MaxItems` |

Lengths count characters. `Pattern` is an [RE2](https://github.com/google/re2/wiki/Syntax) expression that has to match
somewhere in the value; anchor it with `^` and `$` to match all of it. A default has to satisfy the field's own rules.

Every kind also takes these:

| Option | Meaning |
| --- | --- |
| `Label(text)` | Replaces the label made from the key (`starts_on` gives "Starts on") |
| `Help(text)` | A line of guidance shown with the field in the editor. The public API leaves it out |
| `Required()` | An entry needs a value |
| `NotTranslatable()` | All translations of an entry share one value. Without it each language has its own |
| `Searchable()` | The value is part of entry search |
| `Unique()` | No two entries of the type in one language share a value. Cannot go with `Default` |
| `Was(oldKeys...)` | The keys the field had before it was renamed. See [When the model changes](#when-the-model-changes) |
| `AdminOnly()` | The field stays out of everything the public can read. An API token without `entries:read` can neither read nor set it |

`Sortable()` lets the entry list sort by the field. Every kind takes it except multiselects, media and references. A number
sorts by size, a select in the order of its options, a date and time by the moment it stands for, and text by the database's
collation. Entries without a value come last in both directions.

Sorting needs no index: on a list of 20,000 entries, each kind took under 40 ms on a laptop.

An option on a kind that does not take it, such as `MaxLength` on a number, does not compile.

## Keys

A type or field key is ASCII snake_case, starts with a letter and has at most 63 characters. Names an entry already uses
are reserved: its columns (`id`, `type`, `slug`, `title`, `body`, `status` and the rest), `fields`, the built-in list
columns above and `all`.

## How entries store values

An entry write sends the values as `fields`, an object keyed by field key:

```sh
printf 'Authorization: Bearer %s\n' "$CMS_TOKEN" |
  curl -X POST http://localhost:8795/api/v1/admin/entries \
    -H @- -H "Content-Type: application/json" \
    -d '{"type":"event","slug":"meetup","lang":"en","title":"Meetup","fields":{"venue":"Town hall","starts_on":"2027-01-31"}}'
unset CMS_TOKEN
```

The API refuses a value its field does not take with `422` and names the field, such as `fields.venue`. See
[Custom fields](../reference/api.md#custom-fields) for what a save keeps, clears and refuses.

- **Drafts, revisions, releases and scheduled changes** carry the values like the title and body.
- **Changing an entry's type** keeps the values of fields both types declare under the same key and drops the others. A value
  that was admin-only stays behind too, unless the field is admin-only in the new type. To get dropped values back, change
  the type back and restore the earlier revision. An autosave makes none, so change a type with a normal save. An API token
  without `entries:read` cannot change to a type that drops an admin-only field
  or makes a public one admin-only.
- **A link** is checked when the entry that has it is saved or published. An entry that changes its type does not change the
  ones that link to it, not even when a release writes them. They keep the link, and their next save
  is refused until it goes to an entry of the right type. So is publishing a working draft or a release with it; publishing
  an entry that has no working draft changes only its status and does not check its links again.
- **Defaults** apply when an entry is saved or read without a value. An editor can clear a default; the cleared state is
  stored as `null`.
- **Reading never checks.** After a declaration changes, an entry still loads with the values it has. The next save that
  sends or publishes its fields checks them against the new declaration.
- **A field that leaves the code** is no longer returned, but its stored values stay, so adding the field back brings them
  back.
- **`NotTranslatable()`** fields are changed on the default-language entry (or the group's oldest entry when there is none)
  and copied to the other languages, entries in the trash included. When that entry is live, the copy is made when its
  draft is published, also to a live translation: whoever may publish the default-language entry decides the shared values of
  every language. The change is refused when it would take a translation's fields over the 256 KiB limit, or copy a link to
  an entry that changed type. The author of
  a translation therefore sees the shared values of its source, admin-only ones included, even when they may not open the
  source entry. A working draft can change a shared field and then become a translation, as when the first default-language
  entry is written afterwards. Saving or publishing that draft is refused until it sends the source's value, or the source
  is given the draft's.
  An entry in the trash is the one to change only when no translation of its type is outside the trash. When a new
  status, language or type makes an entry that one, its values are copied as after a save, or the change is refused with the
  reason. An entry that changes to a type its translations already have takes their values.
  When only its working draft has that type, the draft keeps the shared values it was saved with; if a translation changes one
  meanwhile, publishing the draft asks for the value.
  A release is refused when a pinned entry would go live with another shared value than it was pinned with. This also
  happens when the release itself changes the value on the default-language entry: publish that entry first, then pin the
  translation again.
  With a shared admin-only field in the type, a new entry could clear a value in the trash that its author may not see. So it
  is refused for a user who may not open the entry in the trash, for an API token without `entries:read`, and in a release or
  a scheduled change for everyone: restore the entry in the trash or delete it for good, or publish the draft yourself. Such a
  token also cannot change an entry to a type that another translation has. Taking an entry off the site then keeps its old
  type.
- **A release** is checked as it will leave the site, with all its entries live and their translations in step. The order of
  its entries therefore does not matter: a link may go to an entry that gets the right type in the same release.
- **Unpublishing or trashing** an entry is never refused for its custom fields. When its working draft holds values that could
  not be published, such as a link to an entry that changed type, the entry keeps the draft's title and body with the values
  it had on the site. If only a shared field is in the way, the shared fields together keep the values the other languages have;
  trashing an entry always does this while a translation is outside the trash. When the draft also changes the language or
  type and the values are not allowed there, the entry keeps its own language, type and slug. A revision with a note keeps
  the draft's version. Scheduling a published entry checks its draft as publishing does, and refuses it.
- **Numbers** are stored as they were sent. One whose value would change when a JSON client reads it as a 64-bit float,
  such as `9007199254740993` or `1e-400`, is refused. Up to 15 digits written without an exponent always fit; use a text
  field for longer ones.
- **`Unique()`** counts working drafts and trashed entries as well. Duplicating an entry leaves unique fields empty, so an
  entry whose type has a field that is both unique and required cannot be duplicated. A value in use is refused, so
  whoever may set the field can find out that some entry has a value, also an entry they cannot open. This goes for
  admin-only fields too.
- **`Searchable()`** adds text, numbers and option labels to entry search. An admin-only field is found by the admin search
  only. When the API starts, it updates the search text of stored entries to the declared fields. Until then, public search
  leaves out an entry whose text is out of date, so a field that is admin-only or gone now is not found or shown. Search
  answers cached with the old text are purged with the update.
- **A file in a media field** counts as used in the media library. After a change to a type's media fields, the API updates
  these counts when it starts.
- **Export and import** keep the values. An import points a reference at the new id of an entry in the same file. A link to
  a file or entry the site does not have is left out and reported, unless the field is required; then the import is refused.
  Everything else is checked as in a save: a file of a type the field does not allow, a link to an entry of another type, a
  unique value that is taken, or a shared value that differs between languages refuses the import. This goes for entries in
  the trash too. A translation may leave
  out a required shared field that its source has, but not clear it. Two entries in one file cannot have the same `id`. An
  entry already on the site keeps its shared values.
  A WordPress (WXR) export has no custom fields.

## Add a taxonomy

Every site has categories and tags, for entries of every type. To group entries by something else, declare a taxonomy beside
the types. This one gives posts and the [events above](#add-a-type) topics, with an archive page per topic:

1. Create a file for the taxonomy, such as `api/internal/model/types/topic.go`:

   ```go
   package types

   import "gocms/api/internal/model"

   var topic = model.Taxonomy{
   	Key: "topic", Label: "Topics", Singular: "topic", Plural: "topics",
   	Nested:     true,
   	Types:      []string{"post", "event"},
   	URLPattern: "/topics/{slug}",
   }
   ```

2. Add it to the list of `Taxonomies` in `api/internal/model/types/types.go`:

   ```go
   return []model.Taxonomy{topic}
   ```

3. Check the declaration and record the new model, as for a type:

   ```sh
   cd api && go test ./internal/model/...
   go run ./cmd/sill model lock
   ```

4. Build and restart the API. Create topics through the [terms routes](../reference/api.md#declared-taxonomies) that categories
   use, with `topic` as the `taxonomy`.

| Option | Meaning |
| --- | --- |
| `Key` | The taxonomy's name in the API: ASCII snake_case, starting with a letter, at most 32 characters. `category`, `tag` and `post_tag` are reserved |
| `Label`, `Singular`, `Plural` | The name in navigation ("Topics") and the words used in a sentence ("topic", "topics"). All three are needed, and they are not translated |
| `Nested` | Lets a term have a parent. Off unless set |
| `Types` | The keys of the types whose entries can have its terms. At least one |
| `URLPattern` | The path of a term's archive without its language prefix: one lower-case segment and `/{slug}`. No type or other taxonomy can start with the same segment. Leave it out for terms without archives |

An entry's term counts only while its taxonomy is declared and lists the entry's type. Otherwise the admin, the site, the
public API and exports leave it out, but it stays stored and comes back when the taxonomy covers the type again.

### Its archives and terms on the site

`/topics/climate/` lists the published entries that have the topic and a page of their own, newest first, ten per page. Later
pages are at `/topics/climate/page/2/`, and another language has its prefix in front, as in `/de/topics/klima/`. The word above
the title is `Singular` with a capital. A nested term's address has only its own slug, and its archive only its own entries.
`/topics/` is not a list, so a page with the slug `topics` can use it. A language cannot take `topics` as its URL prefix. This
is not checked when a new taxonomy arrives, so look for a language with that prefix before you deploy it.

An archive's title and description come from the term, then from the site-wide archive templates in the settings. The defaults
for categories and tags do not apply, so only the term itself can set `noindex`. The sitemap lists an archive that has published entries and is not
`noindex`, and archives that translate each other link with `hreflang`.

The bundled themes show an entry's terms after its body under the taxonomy's `Label`, each linked to its archive. Terms of a
taxonomy without `URLPattern` show without a link and are not in the sitemap. They are still in the public API, so do not put
private information in a term's name.

A theme that wants its own look for the archives adds `taxonomy-topic.astro`, or `taxonomy-topic-climate.astro` for one term,
beside its `archive.astro`. Categories and tags keep `category.astro` and `tag.astro`. In an entry template of your own,
`web/src/components/EntryTerms.astro` renders the list of terms.

## What editors see

The admin reads the types, fields and taxonomies from the API, so a new one shows up after the API restarts, without a change
to the admin. An editor who had the admin open reloads the page to see it.

- **Sidebar.** Pages and Posts come first, then the other types in the order of `types.go`, each with its `Label` and
  `Icon`. An icon name Lucide does not have shows a page icon.
- **New entry.** When a required field has no default, **New event** opens a form with the title and all custom fields,
  because the API stores no entry without its required values. **Create event** makes the draft, with the defaults as the
  form showed them, and opens it in the editor. If you go to another page first, a message there offers to open it.
  For a type without such a field, New opens the editor at once. A required boolean is not such a field: off is its answer
  unless the editor switches it on.
- **Editor.** The custom fields follow the built-in details, in the order of `Fields`, with their labels, help texts and a
  mark on required ones. A value the API refuses shows its message under the field. Autosave waits while a required field is
  empty.
- **Fields shared by all languages** are read-only on a translation, with a link to the default-language entry.
- **Media fields** open a picker that lists only files of the types in `AllowedMIMETypes`, images and documents alike, the
  newest 50 first; **Load more** gets the next ones. A user without the `media:upload` permission sees whether a file is
  chosen and cannot change it.
- **Reference fields** search the target type by title or slug, without the entries in the trash, and show each match with its
  stage and language, 25 at a time; **Load more** at the end of the matches gets the next ones. The chosen entries are listed
  in their stored order. In a field that takes several, buttons on each one move it up or down.
- **A link to a deleted entry** shows as "Missing" and stays until the editor removes it. The API refuses every save of an entry
  with such a link, so the editor asks for it to be removed. An entry in the trash is still there: its title shows, with the
  stage Trash.
- **Admin-only fields** show to everyone who can open the entry in the admin, with the mark "Not public".
- **Entry list.** The columns are those of `ListColumns`. Under **View**, an editor can show, hide and move all built-in columns and
  the type's fields, and sort by a field with `Sortable()`. A reference column names the first three entries it links to. The
  choice of columns for a declared type stays in the browser; to keep it on the account, or share it, save a view.
- **Taxonomies.** Once the code [declares a taxonomy](../reference/api.md#declared-taxonomies), the sidebar item **Categories
  and tags** is called **Taxonomies**, and its screen has a tab for each taxonomy, named by its `Label`. When `Nested` is on,
  the tab shows the terms as a tree and a term has a **Parent** field. In the entry editor, each taxonomy whose `Types` lists
  the entry's type has a row after Tags, where editors add, create and remove terms. A user without the `terms:manage`
  permission has no terms screen; in the editor they see the entry's terms and can only remove them. The API allows more:
  whoever may save an entry can also add existing terms to it with
  [`PUT /api/v1/admin/entries/:id/terms`](../reference/api.md#api). Creating a term needs `terms:manage` there too. The entry
  list, Quick edit and bulk actions do not show these terms.
- **Everywhere else.** Bulk actions, the trash, saved views, the review screen, search and the translations overview work for
  every type and use its `Label` and `Singular`.

A user who may not edit an entry they can open sees the values read-only.

## When the model changes

`api/internal/model/model.lock.json` is a snapshot of the declared types: their keys, and each field's key, kind, rules and
`Was` names. It also has each declared taxonomy's key, `Nested` and `Types`. Labels, help, icons, switches, URL patterns,
`Sortable`, list columns, the order of types and fields and the value of a default are
not in it, so changing those needs no new snapshot. Commit a new one with every other model change, so the pull request shows what
changed. `web/src/lib/declared-fields.ts`, the theme helpers, is generated from the same declarations. Two commands
work with them, from the `api` directory:

```sh
go run ./cmd/sill model check   # compares the code with the snapshot
go run ./cmd/sill model lock    # writes a new snapshot and the theme helpers
```

`model check` exits with an error and names the type and field, or the taxonomy, when a change can hurt entries that are already stored:

| Change | What to do instead |
| --- | --- |
| A field or type is removed | For a renamed field, declare `Was("old_key")`. Move or delete a type's entries first |
| A field's kind, target type or single/list form changes | Add a field with another key |
| A field is required without a default, and is new or was optional | Add `Default`, or drop `Required`. A unique field takes no default, so drop `Required` |
| An optional field with a default becomes required | Drop `Required`: entries that cleared the default have no value |
| A smaller maximum, a larger minimum, a new pattern, fewer file types, a removed option | Keep the old limit or option |
| A field becomes unique, or stops being translatable | Check the stored values first |
| A field stops being admin-only | Add a field with another key. The stored values would become public |
| `Was` loses a key | Keep the key |
| `Was` puts the values of two fields into one | Keep both fields. An entry with both values would lose one |
| A taxonomy is removed, or gets another `Key` | Keep the key, and change `Label` or `URLPattern`. Without the declaration its terms are shown nowhere and its archives answer 404. They stay stored, and declaring it again brings them back |
| A taxonomy no longer covers a type | Keep the type in `Types`. Until it is back, that type's entries do not show their terms |
| A taxonomy is no longer `Nested` | Keep it nested. Stored parents are ignored, and a term's next save clears its parent |

A new field that is optional or has a default, a wider limit and a new option pass; `model check` then names what is not in
the snapshot yet. The Go test `TestModelMatchesItsLock`, which `scripts/check.sh` runs with the others, fails on the same
breaks and also when the snapshot or the theme helpers are out of date. It prints what changed and the command to run.
When a break is intended, run `sill model lock` and commit the new snapshot in the same pull request: the reviewer sees
the break in its diff.

A taxonomy's new `URLPattern` passes, but nothing redirects the old addresses: add a
[redirect with a pattern](../reference/api.md#redirect-rules), such as from `/topics/*` to `/themes/:splat`. To remove a
taxonomy's terms for good, delete them before you remove the declaration.

When an API server starts with a changed model, it publishes the whole site once, so that no cached or static page keeps a
field that is admin-only now. With several servers, the last one to start decides which model is published, and a static
build runs only on a server with that model. When no server with that model has run for about five minutes, one that still
runs publishes the site with its own. While older servers run, they answer visitors and a hosting provider's build with the old
model. Publish the site again when the last one has stopped.

### Rename a field

Give the field its new key and name the old one:

```go
model.Text("place").Required().MaxLength(120).Was("venue"),
```

An entry that has its value under `venue` shows it as `place`, and its next save moves it. Clients use only the new key; the
API refuses `venue`. When you rename the field again, list both keys, latest first: `Was("place", "venue")`. Search text and
the media library follow the value.

### Remove leftover values

Values of a removed field stay in the database, unseen, until you remove them. Run these with the version of `sill` that is
deployed, since they compare the database with the model in the binary:

```sh
sill model orphans       # type, key and how many entries hold it
sill model prune         # the same list and how many values --yes would remove; removes nothing
sill model prune --yes   # removes the values from entries, working drafts and releases
```

`prune --yes` cannot be undone, so take a backup first. It skips keys a field names in `Was`. It works through 100 entries
at a time and queues a publish for the published ones; if it stops with an error, run it again to remove the rest.

Revisions keep the values they were saved with. Restoring a revision does not bring a removed value back.

Do not give the key of a removed admin-only field to a field everyone can read: values stored under it, in entries or in
revisions, would show there.

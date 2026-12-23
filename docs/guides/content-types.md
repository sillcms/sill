# Define a content type

Content types and their custom fields are declared in Go, one file per type in `api/internal/model/types/`. The API checks
the declarations when it starts and serves them, read-only, at `GET /api/v1/admin/content-model`. A change to the model is
a code change: no screen, route or table edits it.

Entries are still limited to the types `post` and `page`, and do not store custom field values yet. A new type or field
appears in the manifest, but no entry can use it until [#770](https://github.com/sillcms/sill/issues/770) lands.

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
   		model.Date("starts_on").Required(),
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

4. Build and restart the API. The manifest lists the type:

   ```sh
   curl -H "Authorization: Bearer $CMS_TOKEN" http://localhost:8795/api/v1/admin/content-model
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
| `URLPattern` | An entry's path without its language prefix: lower-case segments ending in `/{slug}`. Two types cannot share one. Leave it out for a type without pages of its own |
| `ListColumns` | The entry list's columns, in order: `title`, `stage`, `author`, `note`, `by`, `updated`, `tags`, `categories`, `lang`, `published`, or the type's own field keys. At least one |
| `Fields` | Custom fields, in form order |

Every type also has the fields all entries share: title, slug, body, excerpt, cover and SEO. They are not declared.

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
| `Help(text)` | A line of guidance shown with the field |
| `Required()` | An entry needs a value |
| `NotTranslatable()` | All translations of an entry share one value. Without it each language has its own |
| `Searchable()` | The value is part of entry search |
| `Unique()` | No two entries of the type in one language share a value |
| `AdminOnly()` | The field stays out of everything the public can read |

An option on a kind that does not take it, such as `MaxLength` on a number, does not compile.

## Keys

A type or field key is ASCII snake_case, starts with a letter and has at most 63 characters. Names an entry already uses
are reserved: its columns (`id`, `type`, `slug`, `title`, `body`, `status` and the rest), `fields`, the built-in list
columns above and `all`.

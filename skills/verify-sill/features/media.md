---
id: media
sources: [admin/src/routes/_app/media.tsx, admin/src/media*.ts, admin/src/media*.tsx, admin/src/media-library.css, api/internal/media/**, api/internal/httpapi/media*.go, api/internal/storage/**]
last-verified: 374fa0e3 2026-12-11
---
# Media library

Editors and authors upload images and files, find them by name or alt text, and edit each file's alt text and caption in a details panel that also shows where the file is used.

## Sub-features

- `media-upload` uploads a file from the `Upload` button and lists it under `Files` with its type, size and dimensions.
- `media-search` filters by file name, alt text or caption; no match shows `No files match` and `Clear filters`.
- `media-details` opens a file's details: focal point, alt text, caption, `Where this file is used`, `Copy address`, `Download`, `Delete`.
- `media-alt-text` saves alt text for the content language.
- `media-serve` serves the file through the front door with a year-long immutable cache header.

## How to get to it (user POV)

- Sidebar link `Media`, or `/media`.
- The `Upload` button in the page header; dragging files onto the page.
- From an entry's `Cover image` or the SEO panel's `Share image` (`Choose from media`); not covered by a recipe yet.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The library is empty (baseline).

- **Open.** `vs drive open /media --as editor`. Heading `Media` and the empty state `No files yet` are visible.
- **Upload.** `vs drive upload --label Upload --file skills/verify-sill/fixtures/pixel.png`, then `vs drive expect --role button --name "pixel.png, show details"`. The `Uploads` region says `Uploaded 1 of 1 file`; the list shows `PNG · 157 B · 64 × 48`.
- **Details.** `vs drive click --role button --name "pixel.png, show details"`. The `File details` panel shows heading `pixel.png` and `Not used in any entry`.
- **Alt text.** `vs drive fill --role textbox --name "Alt text · EN" --value "A blue rectangle"`, then `vs drive click --role button --name Save`. Cross-check: `vs drive api GET "/api/v1/admin/media?q=pixel"` returns the file with `"alt":"A blue rectangle"`.
- **Search, no match.** `vs drive fill --role searchbox --name "Search media" --value nomatch`, `vs drive press --key Enter`, then `vs drive expect --text "No files match"`.
- **Clear filters.** `vs drive click --role button --name "Clear filters"`, then `vs drive expect --role button --name "pixel.png, show details"`.
- **Served.** Take the file's `url` from the API answer and run `vs drive http GET <url>`. Status 200 and `cache-control: public, max-age=31536000, immutable`.
- **Proof.** `vs drive snapshot --path media/list.aria.yml`, `vs drive shot --path media/list.png` and `vs drive shot --path media/list-mobile.png --mobile`.

The uploaded file stays in the run's media folder until `vs down`.

## Gotchas

- Media is stored on the local disk under the stack folder (`MEDIA_DRIVER=local`). S3 storage is not covered.
- The search box applies on Enter or blur, not while typing. A `fill` alone leaves the old list.
- The alt text button inside a file's list entry is named by the file name, so `expect --role button --name "pixel.png, show details" --text ...` cannot read the alt text. Check alt text through the API.
- The fixture has no EXIF data, so EXIF stripping is not checked here.

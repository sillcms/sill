# Strip photo metadata and refuse decompression bombs on upload (#136)

Uploads are stored byte for byte. A published phone photo carries its EXIF GPS position, camera serial number and editing history. Nothing checks the dimensions an image header declares, so a 50 KB file can claim a 60,000 × 60,000 image that the renderer's resizer (sharp, behind `astro:assets`) then decodes. Event-planner already guards both (`apps/api/internal/handlers/vendorportal/profile_photos.go`: strip metadata, refuse more than 40 megapixels or 12,000 px on a side before decoding).

## Build

In `api/internal/media` (new file `sanitize.go`), applied in `Store.Create` before the bytes reach the storage driver, and again in the S3 signed-upload `complete` step if task storage has landed:

1. **Dimension guard.** Read only the header (`image.DecodeConfig` for JPEG, PNG and GIF; `golang.org/x/image/webp` for WebP; that dependency is allowed). Refuse with a 422 `ValidationError` when either side exceeds 12,000 px or the area exceeds 40,000,000 px. An image whose header cannot be read is refused too.
2. **Metadata strip, without re-encoding** (no quality loss, no cgo):
   - JPEG: drop every `APP1` (EXIF, XMP), `APP13` (IPTC/Photoshop) and `COM` segment. If the EXIF had an Orientation other than 1, write back a minimal EXIF `APP1` that holds only that Orientation tag, so photos stay upright.
   - PNG: drop the `eXIf`, `tEXt`, `zTXt` and `iTXt` chunks; keep everything else, including `iCCP`.
   - WebP: drop the `EXIF` and `XMP ` chunks, and clear their flags in `VP8X`; fix the RIFF size.
   - GIF and SVG: unchanged. SVG handling is the media spec's business.
3. The stored size, the checksum (if any) and the sniffed type describe the sanitized bytes.
4. **Tests** use small fixtures built in the test, not binary files from the internet:
   - A JPEG with GPS EXIF and Orientation 6 comes out with no GPS and with Orientation 6.
   - A PNG with `tEXt` loses it and still decodes.
   - A WebP with EXIF loses it and still decodes.
   - A header declaring 20,000 × 20,000 is refused before any decode.
   - Every output still decodes with the standard library.
5. **Docs:** one paragraph in the media section of `docs/reference/api.md`.

## Done when

An uploaded phone photo has no location data and stays upright, oversized headers are refused, and `scripts/check.sh` passes.

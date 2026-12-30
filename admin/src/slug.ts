import { ApiError } from './api';
import { randomEnding } from './entry-list';

// The mirror of the server's slug canonicaliser (api/internal/slug), proven
// against the same shared/slug-cases.json table. The server stays authoritative:
// browser and Go Unicode versions can differ for newly encoded characters.
const MAX_SCALAR_VALUES = 200;
const MAX_BYTES = 200;
const MAX_ENCODED_BYTES = 600;

// A part starts with a Unicode letter or decimal digit; letters, decimal
// digits and combining marks follow. That refuses leading marks, invisible
// format characters, bidi controls, spaces and punctuation.
const PART = /^[\p{L}\p{Nd}][\p{L}\p{Nd}\p{M}]*$/u;
const LETTER = /^\p{L}$/u;
const LATIN = /^\p{Script=Latin}$/u;
const DIGIT = /^\p{Nd}$/u;
const MARK = /^\p{M}$/u;

const utf8Bytes = (rune: string) => {
  const code = rune.codePointAt(0) ?? 0;
  return code <= 0x7f ? 1 : code <= 0x7ff ? 2 : code <= 0xffff ? 3 : 4;
};

// encodeSlug is the canonical network spelling: every non-unreserved UTF-8
// byte percent-encoded with uppercase hex. A slug holds only letters, digits,
// marks and dashes, so encodeURIComponent encodes exactly those bytes.
export const encodeSlug = (slug: string) => encodeURIComponent(slug);

function grammarValid(s: string): boolean {
  if (s === '' || [...s].length > MAX_SCALAR_VALUES) return false;
  let bytes = 0;
  for (const rune of s) bytes += utf8Bytes(rune);
  if (bytes > MAX_BYTES || encodeSlug(s).length > MAX_ENCODED_BYTES) return false;
  return s.split('-').every((part) => PART.test(part));
}

// The stored spelling of a typed slug: NFC, Unicode default lowercase, NFC;
// null when the result breaks the grammar or a length limit.
export function canonicalSlug(input: string): string | null {
  const canonical = input.normalize('NFC').toLowerCase().normalize('NFC');
  return grammarValid(canonical) ? canonical : null;
}

export const validSlug = (s: string) => canonicalSlug(s) === s;

// Cut at a UTF-8 boundary within maxBytes, then drop trailing dashes.
export function truncateSlug(s: string, maxBytes = MAX_BYTES): string {
  let bytes = 0;
  let out = '';
  for (const rune of s) {
    const size = utf8Bytes(rune);
    if (bytes + size > maxBytes || [...out].length >= MAX_SCALAR_VALUES) break;
    bytes += size;
    out += rune;
  }
  return out.replace(/-+$/, '');
}

// slugify derives a slug from a title: Latin accents drop with their combining
// marks ("Café" -> "cafe"), letters of other scripts and their marks are kept,
// everything outside the grammar becomes a dash. A title with no usable
// characters gives "".
export function slugify(title: string): string {
  let out = '';
  let keepMark = false;
  for (const rune of title.normalize('NFD')) {
    if (LETTER.test(rune)) {
      const latin = LATIN.test(rune);
      const ascii = /^[a-zA-Z]$/.test(rune);
      if (ascii || !latin) out += rune;
      keepMark = (ascii || !latin) && !latin;
    } else if (DIGIT.test(rune)) {
      out += rune;
      keepMark = true;
    } else if (MARK.test(rune)) {
      if (keepMark) out += rune;
    } else {
      if (out !== '' && !out.endsWith('-')) out += '-';
      keepMark = false;
    }
  }
  const trimmed = truncateSlug(out.replace(/^-+|-+$/g, '').normalize('NFC').toLowerCase().normalize('NFC'));
  return canonicalSlug(trimmed) ?? '';
}

const ENDING = /-([a-z][0-9]){3}$/;
// The placeholder drafts got before endings had that shape.
const OLD_PLACEHOLDER = /^untitled-(?=[a-z]*[0-9])[0-9a-z]{6}$/;
// A slug is at most 200 bytes, and a cut may not end in a dash.
const beforeEnding = (slug: string) => truncateSlug(slug, 190);

// Whether a slug still follows the title: nobody chose it, it came from the
// title, with an ending when that was taken, or it is a new entry's placeholder.
export function followsTitle(slug: string, title: string): boolean {
  const own = slugify(title);
  if (own === 'untitled' && OLD_PLACEHOLDER.test(slug)) return true;
  return slug === own || (ENDING.test(slug) && slug.replace(ENDING, '') === (beforeEnding(own) || 'untitled'));
}

// Two entries of a type and language cannot share a slug, but they may share a
// title, as a monthly meetup does. The second one gets a random ending.
export const slugTaken = (err: unknown) => err instanceof ApiError && err.status === 409 && err.problem.code !== 'user_changed';
export const withRandomEnding = (slug: string) => `${beforeEnding(slug)}-${randomEnding()}`;

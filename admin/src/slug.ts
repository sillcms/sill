import { ApiError } from './api';
import { randomEnding } from './entry-list';

// The mirror of the server's slug canonicaliser (api/internal/slug), proven
// against the same shared/slug-cases.json table. The server stays authoritative:
// browser and Go Unicode versions can differ for newly encoded characters.
const MAX_SCALAR_VALUES = 200;
const MAX_BYTES = 200;
const MAX_ENCODED_BYTES = 600;
// Well below the 30 non-starters after which Go's stream-safe normaliser
// inserts U+034F, which JavaScript does not do.
const MAX_COMBINING_RUN = 8;

// A part starts with a Unicode letter or decimal digit; letters, decimal
// digits and combining marks follow. That refuses leading marks, invisible
// format characters, bidi controls, spaces and punctuation.
const PART = /^[\p{L}\p{Nd}][\p{L}\p{Nd}\p{M}]*$/u;
const LETTER = /^\p{L}$/u;
const LATIN = /^\p{Script=Latin}$/u;
const DIGIT = /^\p{Nd}$/u;
const MARK = /^\p{M}$/u;
// Characters that draw nothing, variation selectors included; some of them are
// letters or marks.
const IGNORABLE = /\p{Default_Ignorable_Code_Point}/u;

const utf8Bytes = (rune: string) => {
  const code = rune.codePointAt(0) ?? 0;
  return code <= 0x7f ? 1 : code <= 0x7ff ? 2 : code <= 0xffff ? 3 : 4;
};

// encodeSlug is the canonical network spelling: every non-unreserved UTF-8
// byte percent-encoded with uppercase hex. A slug holds only letters, digits,
// marks and dashes, so encodeURIComponent encodes exactly those bytes.
export const encodeSlug = (slug: string) => encodeURIComponent(slug);

function combiningRunValid(s: string): boolean {
  let run = 0;
  for (const rune of s.normalize('NFD')) {
    if (MARK.test(rune)) {
      run += 1;
      if (run > MAX_COMBINING_RUN) return false;
    } else {
      run = 0;
    }
  }
  return true;
}

function grammarValid(s: string): boolean {
  if (s === '' || [...s].length > MAX_SCALAR_VALUES || !combiningRunValid(s)) return false;
  let bytes = 0;
  for (const rune of s) bytes += utf8Bytes(rune);
  if (bytes > MAX_BYTES || encodeSlug(s).length > MAX_ENCODED_BYTES || IGNORABLE.test(s)) return false;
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

const LATIN_ASCII = new Map<string, string>([
  ['ß', 'ss'], ['ẞ', 'ss'],
  ['æ', 'ae'], ['Æ', 'ae'],
  ['œ', 'oe'], ['Œ', 'oe'],
  ['ø', 'o'], ['Ø', 'o'],
  ['ł', 'l'], ['Ł', 'l'],
  ['đ', 'd'], ['Đ', 'd'],
  ['ð', 'd'], ['Ð', 'd'],
  ['þ', 'th'], ['Þ', 'th'],
  ['ħ', 'h'], ['Ħ', 'h'],
  ['ŋ', 'n'], ['Ŋ', 'n'],
  ['ı', 'i'],
]);

// An invisible letter or mark goes from a title without a trace; a format
// character such as a joiner stays a break between words.
const INVISIBLE_IN_TITLE = /(?=[\p{L}\p{M}])\p{Default_Ignorable_Code_Point}/gu;

// Dropped from a title. Past 30 marks Go and JavaScript order them differently, so
// the title is first decomposed character by character, which orders nothing, and
// normalised as a whole only once the long runs are gone.
const OVERLONG_MARKS = new RegExp(`\\p{M}{${MAX_COMBINING_RUN + 1},}`, 'gu');

type SlugifyOptions = { keepLatinAccents?: boolean };

// slugify derives a slug from a title: Latin accents drop with their combining
// marks ("Café" -> "cafe"), Latin letters without an ASCII base are spelled out
// or kept, letters of other scripts and their marks are kept, and everything
// outside the grammar becomes a dash. A title with no usable characters gives "".
export function slugify(title: string, options: SlugifyOptions = {}): string {
  let out = '';
  let keepMark = false;
  const decomposed = [...title.replace(INVISIBLE_IN_TITLE, '')].map((rune) => rune.normalize('NFD')).join('');
  for (const rune of decomposed.replace(OVERLONG_MARKS, '').normalize('NFD')) {
    const spelling = LATIN_ASCII.get(rune);
    if (!options.keepLatinAccents && spelling !== undefined) {
      out += spelling;
      keepMark = false;
    } else if (LETTER.test(rune)) {
      out += rune;
      keepMark = options.keepLatinAccents === true || !LATIN.test(rune);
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

// slugifyKept is the keyword comparison's kept form: accents stay, while the
// accent-free title suggestion form stays available through slugify.
export const slugifyKept = (text: string) => slugify(text, { keepLatinAccents: true });

const ENDING = /-([a-z][0-9]){3}$/;
// The placeholder drafts got before endings had that shape.
const OLD_PLACEHOLDER = /^untitled-(?=[a-z]*[0-9])(?=[0-9]*[a-z])[0-9a-z]{6}$/;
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

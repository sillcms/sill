// The mirror of the server's slug canonicaliser (api/internal/slug), proven
// against the same shared/slug-cases.json table as the server and the admin.
// The server stays authoritative: browser and Go Unicode versions can differ
// for newly encoded characters.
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
  for (const rune of s.normalize("NFD")) {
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
  if (s === "" || [...s].length > MAX_SCALAR_VALUES || !combiningRunValid(s)) return false;
  let bytes = 0;
  for (const rune of s) bytes += utf8Bytes(rune);
  if (bytes > MAX_BYTES || encodeSlug(s).length > MAX_ENCODED_BYTES || IGNORABLE.test(s)) return false;
  return s.split("-").every((part) => PART.test(part));
}

// The stored spelling of a typed slug: NFC, Unicode default lowercase, NFC;
// null when the result breaks the grammar or a length limit.
export function canonicalSlug(input: string): string | null {
  const canonical = input.normalize("NFC").toLowerCase().normalize("NFC");
  return grammarValid(canonical) ? canonical : null;
}

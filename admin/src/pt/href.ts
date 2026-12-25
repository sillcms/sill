// What the editor says about an address linkHref refuses.
export const LINK_RULE = 'Use a site path like /about/, an http(s) address, mailto: or tel:, without spaces or backslashes. Write a lone % as %25.';

// The site refuses an address with a space, and people type phone numbers with them.
export function phoneWithoutSpaces(href: string): string {
  return /^\s*tel:/i.test(href) ? href.replace(/\s/g, '') : href;
}

// The link addresses the editor keeps: http(s), mailto:, tel: and site paths.
// Anything else (javascript:, data:, vbscript:, protocol-relative //host) is
// refused. Control characters and backslashes are refused anywhere, because
// browsers drop the first and read `/\host` as `//host`.
export function safeHref(href: string): string | null {
  const value = href.trim();
  if (/[\\\x00-\x1f\x7f]/.test(value)) return null;
  return /^(https?:\/\/|mailto:|tel:|\/(?!\/))/i.test(value) ? phoneWithoutSpaces(value) : null;
}

// Whether a save takes an address on a button, card or logo. It is
// content.storableLinkHref in Go: what linkHref keeps, and a backslash after
// the start of a path or URL, which stored buttons can have.
export function apiTakes(href: string): boolean {
  if (/^(?:mailto|tel):/i.test(href)) return /^[^:]+:[^\x00-\x20\x7f\\]+$/.test(href);
  if (/[\p{White_Space}\p{Cc}]/u.test(href)) return false;
  if (href.startsWith('/')) return !/^\/[/\\]/.test(href);
  const url = /^https?:\/\/(?:[^/?#@\\]*@)?([^/?#@]+)(\/[^?#]*)?(?:\?[^#]*)?(#.*)?$/i.exec(href);
  if (!url) return false;
  const [, host = '', path = '', fragment = ''] = url;
  // Go takes only bytes outside ASCII, and %25, as escapes in a host.
  return /^(?:\[[^\]]+\]|(?:[^:\\^`{|}%]|%[89a-f][\da-f]|%25)+)(?::\d*)?$/i.test(host) && !/%(?![\da-f]{2})/i.test(path + fragment);
}

// The address of a link in a text, or on a button, card or logo, as it is
// saved, or null when the site would leave the link out. content.ValidLinkHref
// in Go is the rule, and both are tested with the same addresses.
export function linkHref(href: string): string | null {
  const value = safeHref(href);
  return value !== null && apiTakes(value) ? value : null;
}

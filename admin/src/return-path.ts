import { z } from 'zod';

export const DEFAULT_RETURN_PATH = '/';

// Never resolves to a real host, so a value that leaves it was an absolute or
// protocol-relative link.
const PROBE_ORIGIN = 'https://return-path.invalid';

// safeReturnPath keeps an admin path from a ?redirect= value and turns
// anything else into the dashboard. The value comes from the URL, so anyone
// can craft a link with their own.
export function safeReturnPath(value: unknown): string {
  if (typeof value !== 'string' || !value.startsWith('/')) return DEFAULT_RETURN_PATH;
  // The URL parser reads "\" as "/" and drops tabs and newlines, as browsers
  // do, so "//evil", "/\evil.example" and "/<tab>/evil" all leave the origin.
  let url: URL;
  try {
    url = new URL(value, PROBE_ORIGIN);
  } catch {
    return DEFAULT_RETURN_PATH;
  }
  if (url.origin !== PROBE_ORIGIN) return DEFAULT_RETURN_PATH;
  // Dot segments can leave a protocol-relative path: "/.//evil.example" becomes "//evil.example".
  // The login page itself would land the editor on the form again.
  if (url.pathname.startsWith('//') || url.pathname === '/login') return DEFAULT_RETURN_PATH;
  return `${url.pathname}${url.search}${url.hash}`;
}

// returnPathParam is the ?redirect= field of the /login search. It checks the
// value again because a login URL can be typed or shared, not only built by
// the session guard; a non-string (?redirect=42) becomes undefined.
export const returnPathParam = z
  .string()
  .optional()
  .catch(undefined)
  .transform((r) => (r === undefined ? undefined : safeReturnPath(r)));

// loginSearch is the /login search for a sign-in that should come back to
// href. It leaves ?redirect out for the dashboard, so the plain URL stays /login.
export function loginSearch(href: string): { redirect?: string } {
  const path = safeReturnPath(href);
  return path === DEFAULT_RETURN_PATH ? {} : { redirect: path };
}

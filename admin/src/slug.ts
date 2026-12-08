// The server's rule: lowercase ASCII letters and digits in parts joined by
// single dashes, at most 200 bytes. Accents are dropped ("Café" -> "cafe");
// a title with no Latin letters gives "", and the slug then stays as it was.
export function slugify(title: string): string {
  return title
    .normalize('NFKD')
    .replace(/[̀-ͯ]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 200)
    .replace(/-+$/, '');
}

import { expect, test } from "bun:test";
import { htmlWithSiteIcon } from "./site-icon";

const hrefs = { icon: "/icon-32.png", appleTouch: "/icon-180.png" };

test("only the rel attribute decides whether a head link is an icon", () => {
  const page = `<!doctype html><html><head><link data-rel="icon" rel="stylesheet" href="/site.css"><link data-rel="stylesheet" rel="icon" href="/theme.ico"></head><body>Page</body></html>`;
  const html = htmlWithSiteIcon(page, hrefs);
  expect(html).toContain(`<link data-rel="icon" rel="stylesheet" href="/site.css">`);
  expect(html).not.toContain("/theme.ico");
});

test("a closing head inside a comment is not the document head", () => {
  const page = `<!doctype html><html><head><!-- insert before </head> --><link rel="icon" href="/theme.ico"></head><body>Page</body></html>`;
  const html = htmlWithSiteIcon(page, hrefs);
  expect(html).toContain(`<!-- insert before </head> -->`);
  expect(html).not.toContain("/theme.ico");
  expect(html.indexOf(`sizes="32x32"`)).toBeGreaterThan(html.indexOf("-->"));
});

test("unicode lowercase expansion cannot move the head offsets", () => {
  const page = `<head><title>İstanbul</title><link rel="icon" href="/theme.ico"></head><body>Page</body>`;
  const html = htmlWithSiteIcon(page, hrefs);
  expect(html).toContain(`<title>İstanbul</title>`);
  expect(html).not.toContain("/theme.ico");
  expect(html).toContain(`sizes="32x32"`);
});

test("an implicit head's icon links are replaced", () => {
  const page = `<!doctype html><html><title>Page</title><link rel="icon" href="/theme.ico"></head><body>Page</body></html>`;
  const html = htmlWithSiteIcon(page, hrefs);
  expect(html).not.toContain("/theme.ico");
  expect(html).toContain(`sizes="32x32"`);
});

import { expect, test } from "bun:test";
import { memoizeMenus, navLinks, type NavLink } from "./menus";

const fallback: NavLink[] = [{ label: "Home", href: "/", newTab: false, children: [] }];

test("navLinks falls back when the menu is missing or empty", () => {
  expect(navLinks(null, fallback)).toEqual(fallback);
  expect(navLinks({ items: [] }, fallback)).toEqual(fallback);
});

test("navLinks keeps menu order, nesting and new-tab flags", () => {
  const links = navLinks(
    {
      items: [
        {
          label: "About",
          href: "/about/",
          new_tab: false,
          children: [{ label: "Team", href: "/team/", new_tab: false, children: [] }],
        },
        { label: "Docs", href: "https://example.com/docs", new_tab: true, children: [] },
      ],
    },
    fallback,
  );
  expect(links).toEqual([
    {
      label: "About",
      href: "/about/",
      newTab: false,
      children: [{ label: "Team", href: "/team/", newTab: false, children: [] }],
    },
    { label: "Docs", href: "https://example.com/docs", newTab: true, children: [] },
  ]);
});

test("navLinks drops items without an href and falls back if none remain", () => {
  expect(navLinks({ items: [{ label: "Broken", new_tab: false }] }, fallback)).toEqual(fallback);
});

test("memoizeMenus loads each location and language once", async () => {
  const calls: string[] = [];
  const load = memoizeMenus(async (location, lang) => {
    calls.push(`${location}/${lang}`);
    return `${location}:${lang}`;
  });
  expect(await load("main", "en")).toBe("main:en");
  expect(await load("main", "en")).toBe("main:en");
  expect(await load("main", "he")).toBe("main:he");
  expect(calls).toEqual(["main/en", "main/he"]);
});

test("navLinks keeps a label-only heading with its children and drops an empty one", () => {
  const links = navLinks(
    {
      items: [
        {
          label: "Products",
          new_tab: false,
          children: [
            { label: "Widgets", href: "/widgets/", new_tab: false, children: [] },
            { label: "More", new_tab: false, children: [] },
          ],
        },
        { label: "Empty", new_tab: false, children: [] },
      ],
    },
    fallback,
  );
  expect(links).toEqual([
    {
      label: "Products",
      newTab: false,
      children: [{ label: "Widgets", href: "/widgets/", newTab: false, children: [] }],
    },
  ]);
});

test("navLinks writes a media link on the media origin root-relative in a static export", () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    const links = navLinks(
      { items: [{ label: "Download", href: "http://localhost:4321/media/2026/12/file.pdf?download=1", new_tab: false, children: [] }] },
      fallback,
    );
    expect(links[0]?.href).toBe("/media/2026/12/file.pdf?download=1");
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
});

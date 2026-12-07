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

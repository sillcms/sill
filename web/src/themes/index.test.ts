import { expect, test } from "bun:test";
import { withRequestSettings } from "../lib/cms";
import { activeTheme, getTheme, getThemeKey, themes } from "./index";
import * as twentyTwentyFive from "./twentytwentyfive";

test("the registry maps the starter theme contract", () => {
  const starter = themes.starter;
  expect(starter.meta.key).toBe("starter");
  expect(starter.Layout).toBeTruthy();
  expect(starter.Entry).toBeTruthy();
  expect(starter.List).toBeTruthy();
  expect(starter.Search).toBeTruthy();
  expect(starter.NotFound).toBeTruthy();
  expect(starter.tokens.light.bg).toBe("#ffffff");
  expect(starter.tokens.dark.bg).toBe("#36454f");
});

test("the registry maps the business theme contract", () => {
  const business = themes.business;
  expect(business.meta.key).toBe("business");
  expect(business.Layout).toBeTruthy();
  expect(business.Entry).toBeTruthy();
  expect(business.List).toBeTruthy();
  expect(business.Search).toBeTruthy();
  expect(business.NotFound).toBeTruthy();
});

test("the registry maps the Twenty Twenty-Five theme contract", () => {
  const theme = themes.twentytwentyfive;
  expect(theme.meta).toBe(twentyTwentyFive.meta);
  expect(theme.tokens).toBe(twentyTwentyFive.tokens);
  expect(theme.Layout).toBe(twentyTwentyFive.Layout);
  expect(theme.Entry).toBe(twentyTwentyFive.Entry);
  expect(theme.List).toBe(twentyTwentyFive.List);
  expect(theme.Search).toBe(twentyTwentyFive.Search);
  expect(theme.NotFound).toBe(twentyTwentyFive.NotFound);
  expect(theme.Layout).not.toBe(themes.starter.Layout);
  expect(theme.Layout).not.toBe(themes.business.Layout);
  expect(getThemeKey("twentytwentyfive")).toBe("twentytwentyfive");
  expect(getTheme("twentytwentyfive")).toBe(theme);
});

test("getThemeKey accepts a registered key and falls back to starter", () => {
  expect(getThemeKey("starter")).toBe("starter");
  expect(getThemeKey("business")).toBe("business");
  expect(getThemeKey("not-a-theme")).toBe("starter");
  expect(getThemeKey("constructor")).toBe("starter");
  expect(getThemeKey("")).toBe("starter");
});

test("getTheme reads SITE_THEME and falls back to starter", () => {
  const original = process.env.SITE_THEME;
  try {
    process.env.SITE_THEME = "starter";
    expect(getTheme().meta.key).toBe("starter");
    process.env.SITE_THEME = "business";
    expect(getTheme().meta.key).toBe("business");
    process.env.SITE_THEME = "not-a-theme";
    expect(getTheme().meta.key).toBe("starter");
    expect(getTheme("constructor").meta.key).toBe("starter");
    delete process.env.SITE_THEME;
    expect(getTheme().meta.key).toBe("starter");
  } finally {
    if (original === undefined) delete process.env.SITE_THEME;
    else process.env.SITE_THEME = original;
  }
});

test("the theme chosen in the admin wins over SITE_THEME, and one that left the code gives way to starter", () => {
  const original = process.env.SITE_THEME;
  try {
    process.env.SITE_THEME = "business";
    expect(activeTheme({}).meta.key).toBe("business");
    expect(activeTheme({ theme: { key: "twentytwentyfive", options: {} } }).meta.key).toBe("twentytwentyfive");
    expect(activeTheme({ theme: { key: "gone", options: {} } }).meta.key).toBe("starter");
  } finally {
    if (original === undefined) delete process.env.SITE_THEME;
    else process.env.SITE_THEME = original;
  }
});

test("Sill's own themes declare no section styles, and the renderer serves the active theme's without their components", async () => {
  for (const theme of Object.values(themes)) expect(theme.sectionStyles).toBeUndefined();
  const starter = themes.starter;
  const themeBefore = process.env.SITE_THEME;
  const component = () => null;
  themes.starter = {
    ...starter,
    sectionStyles: { sectionCards: [{ key: "diagram", label: "Diagram", description: "Cards joined by arrows.", component }] },
  };
  // The theme chosen in the admin has the styles; SITE_THEME is named beside it.
  process.env.SITE_THEME = "business";
  const fetchBefore = globalThis.fetch;
  globalThis.fetch = Object.assign(async () => Response.json({ data: { languages: {}, theme: { key: "starter", options: {} } } }), { preconnect: fetchBefore.preconnect });
  try {
    const { GET } = await import("../pages/section-styles.json");
    const response = await withRequestSettings(() => GET(Object.create(null)));
    expect(await response.json()).toEqual({
      theme: "starter",
      server_theme: "business",
      styles: { sectionCards: [{ key: "diagram", label: "Diagram", description: "Cards joined by arrows." }] },
    });
  } finally {
    globalThis.fetch = fetchBefore;
    themes.starter = starter;
    if (themeBefore === undefined) delete process.env.SITE_THEME;
    else process.env.SITE_THEME = themeBefore;
  }
});

test("the section styles question reads the settings fresh even inside a request that already read them", async () => {
  let key = "starter";
  const fetchBefore = globalThis.fetch;
  globalThis.fetch = Object.assign(async () => Response.json({ data: { languages: {}, theme: { key, options: {} } } }), { preconnect: fetchBefore.preconnect });
  try {
    const { GET } = await import("../pages/section-styles.json");
    const { siteSettings } = await import("../lib/cms");
    await withRequestSettings(async () => {
      expect((await siteSettings()).theme?.key).toBe("starter");
      key = "business";
      const response = await GET(Object.create(null));
      expect((await response.json()).theme).toBe("business");
    });
  } finally {
    globalThis.fetch = fetchBefore;
  }
});

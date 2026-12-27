import { expect, test } from "bun:test";
import type { SiteSettings } from "./cms";
import { imageOption, readStylesheetName, stylesheetName, textOption, themeStylesheet } from "./theme-options";

const logo = { url: "/media/logo.png", width: 300, height: 80, version: "01234567" };
const settings: SiteSettings = { languages: {}, theme: { key: "business", options: { accent: "#0057B8", logo, opening_hours: "Mon to Fri" } } };

test("a theme reads its own options and never another theme's", () => {
  expect(textOption(settings, "business", "opening_hours")).toBe("Mon to Fri");
  expect(imageOption(settings, "business", "logo")).toEqual(logo);
  expect(textOption(settings, "starter", "opening_hours")).toBe("");
  expect(imageOption(settings, "starter", "logo")).toBeUndefined();
  expect(textOption({ languages: {} }, "business", "accent")).toBe("");
  // A value of the other kind is no value.
  expect(textOption(settings, "business", "logo")).toBe("");
  expect(imageOption(settings, "business", "accent")).toBeUndefined();
});

test("the stylesheet's address changes with the accent, so a cache never mixes two", () => {
  expect(themeStylesheet(settings, "business")).toBe("/theme/business.0057b8.css");
  expect(themeStylesheet({ ...settings, theme: { key: "business", options: { accent: "#9b1c1c" } } }, "business")).toBe("/theme/business.9b1c1c.css");
  expect(themeStylesheet(settings, "starter")).toBe("/theme/starter.css");
  expect(themeStylesheet({ languages: {} }, "business")).toBe("/theme/business.css");
  expect(stylesheetName("business", "red;}")).toBe("business");
});

test("readStylesheetName reads only what stylesheetName writes", () => {
  expect(readStylesheetName(stylesheetName("business", "#0057B8"))).toEqual({ theme: "business", accent: "#0057b8" });
  expect(readStylesheetName("starter")).toEqual({ theme: "starter" });
  for (const name of ["business.0057B8", "business.fff", "business.0057b8.x", "business.", ".0057b8", ""]) expect(readStylesheetName(name), name).toBeUndefined();
});

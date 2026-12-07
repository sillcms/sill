import { expect, test } from "bun:test";
import themesData from "../themes/themes.json";
import { contrastRatio, getTheme, getThemeKey, themeCss, themeTokens, type ThemeDefinition } from "./theme";

const themes = Object.entries((themesData as unknown as { themes: Record<string, ThemeDefinition> }).themes);

test("theme catalog holds ten palettes", () => {
  expect(themes.length).toBe(10);
});

test("all themes meet WCAG AA contrast for text and accent pairs in light and dark", () => {
  for (const [key, theme] of themes) {
    const tokens = themeTokens(theme);
    for (const mode of ["light", "dark"] as const) {
      const colors = tokens[mode];
      const pairs = [
        ["body", colors.text, colors.bg],
        ["body on surface", colors.text, colors.surface],
        ["muted", colors.muted, colors.bg],
        ["accent", colors.accent, colors.bg],
        ["on accent", colors.onAccent, colors.accent],
      ] as const;
      for (const [label, foreground, background] of pairs) {
        const passes = contrastRatio(foreground, background) >= 4.5;
        if (!passes) console.error(`${key} ${mode} ${label}: ${contrastRatio(foreground, background)}`);
        expect(passes).toBe(true);
      }
    }
  }
});

test("themeCss emits raw mode colors, light-dark(), and the mandatory fallbacks", () => {
  const css = themeCss(getTheme("modern-minimalist"));
  expect(css).toContain("--color-bg-light:");
  expect(css).toContain("--color-bg-dark:");
  expect(css).toContain("light-dark(var(--color-bg-light), var(--color-bg-dark))");
  expect(css).toContain("@media (prefers-color-scheme: dark)");
  expect(css).toContain('meta[name="color-scheme"][content="dark"]');
  expect(css).toContain("--font-heading:");
  expect(css).toContain("--space-4:");
  expect(css).toContain("--radius-2:");
});

test("getThemeKey uses SITE_THEME when valid and the catalog default otherwise", () => {
  const original = process.env.SITE_THEME;
  try {
    process.env.SITE_THEME = "ocean-depths";
    expect(getThemeKey()).toBe("ocean-depths");
    process.env.SITE_THEME = "not-a-theme";
    expect(getThemeKey()).toBe((themesData as unknown as { default: string }).default);
    delete process.env.SITE_THEME;
    expect(getThemeKey()).toBe((themesData as unknown as { default: string }).default);
  } finally {
    if (original === undefined) delete process.env.SITE_THEME;
    else process.env.SITE_THEME = original;
  }
});

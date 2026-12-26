import { expect, test } from "bun:test";
import { themes } from "../themes";
import { tokens } from "../themes/starter/tokens";
import { contrastRatio, relativeLuminance, themeCss, withAccent } from "./theme";

test("contrastRatio and relativeLuminance calculate WCAG values", () => {
  expect(contrastRatio("#000000", "#ffffff")).toBeCloseTo(21, 5);
  expect(contrastRatio("#ffffff", "#ffffff")).toBeCloseTo(1, 5);
  expect(relativeLuminance("#ffffff")).toBeCloseTo(1, 5);
  expect(relativeLuminance("#000000")).toBeCloseTo(0, 5);
});

test("starter tokens meet WCAG AA contrast for text and accent pairs in light and dark", () => {
  for (const mode of ["light", "dark"] as const) {
    const colors = tokens[mode];
    const pairs = [
      ["body", colors.text, colors.bg],
      ["body on surface", colors.text, colors.surface],
      ["muted", colors.muted, colors.bg],
      ["muted on surface", colors.muted, colors.surface],
      ["accent", colors.accent, colors.bg],
      ["accent on surface", colors.accent, colors.surface],
      ["on accent", colors.onAccent, colors.accent],
    ] as const;
    for (const [label, foreground, background] of pairs) {
      const ratio = contrastRatio(foreground, background);
      if (ratio < 4.5) console.error(`starter ${mode} ${label}: ${ratio}`);
      expect(ratio).toBeGreaterThanOrEqual(4.5);
    }
  }
});

test("themeCss emits raw mode colors, light-dark(), and the mandatory fallbacks", () => {
  const css = themeCss(tokens);
  expect(css).toContain("--color-bg-light: #ffffff;");
  expect(css).toContain("--color-bg-dark: #36454f;");
  expect(css).toContain("light-dark(var(--color-bg-light), var(--color-bg-dark))");
  expect(css).toContain("@media (prefers-color-scheme: dark)");
  expect(css).toContain('meta[name="color-scheme"][content="dark"]');
  expect(css).toContain("--font-heading:");
  expect(css).toContain("--space-4:");
  expect(css).toContain("--radius-2:");
});

test("a chosen accent reads on every theme in light and in dark mode", () => {
  for (const [name, theme] of Object.entries(themes)) {
    // The API takes these for every theme; pure black needs the largest change for dark mode.
    for (const accent of ["#0057b8", "#9b1c1c", "#1f6f3d", "#000000"]) {
      const colored = withAccent(theme.tokens, accent);
      expect(colored.light.accent, `${name} ${accent}`).toBe(accent);
      for (const mode of [colored.light, colored.dark]) {
        for (const other of [mode.bg, mode.surface, mode.onAccent]) {
          expect(contrastRatio(mode.accent, other), `${name} ${accent} ${mode.accent} with ${other}`).toBeGreaterThanOrEqual(4.5);
        }
      }
      expect({ ...colored.dark, accent: "" }).toEqual({ ...theme.tokens.dark, accent: "" });
    }
  }
});

import { expect, test } from "bun:test";
import { contrastRatio } from "../../lib/theme";
import { tokens } from "./tokens";

test("business theme meets WCAG AA contrast for text and accent pairs", () => {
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
      if (ratio < 4.5) console.error(`${mode} ${label}: ${ratio}`);
      expect(ratio).toBeGreaterThanOrEqual(4.5);
    }
  }
});

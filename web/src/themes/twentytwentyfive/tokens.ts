import type { ThemeModeTokens, ThemeTokens } from "../../lib/theme";

// Twenty Twenty-Five's default style has one light palette and no dark mode,
// so both modes share it.
const palette: ThemeModeTokens = {
  bg: "#ffffff",
  surface: "#fbfaf3",
  text: "#111111",
  muted: "#686868",
  accent: "#503aa8",
  onAccent: "#ffffff",
  border: "#cfcfcf",
};

export const tokens: ThemeTokens = { light: palette, dark: palette };

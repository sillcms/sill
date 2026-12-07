// Theme data becomes design tokens here. The palette values stay in
// themes.json; this module computes the accessible pairs and emits CSS custom
// properties with light-dark() plus media-query and manual-override fallbacks.
import themesData from "../themes/themes.json";

export type ThemeDefinition = {
  name: string;
  ink: string;
  paper: string;
  accent: string;
  accent2: string;
  highlight?: string;
  heading: "serif" | "sans";
};

export type ThemeMode = "light" | "dark";
export type ThemeModeTokens = {
  bg: string;
  surface: string;
  text: string;
  muted: string;
  accent: string;
  onAccent: string;
  border: string;
};
export type ThemeTokens = { light: ThemeModeTokens; dark: ThemeModeTokens };

type ThemesFile = { default: string; themes: Record<string, ThemeDefinition> };
const catalog = themesData as unknown as ThemesFile;

const sans = 'ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif';
const serif = 'ui-serif, Georgia, Cambria, "Times New Roman", Times, serif';

function rgb(hex: string): [number, number, number] {
  const match = /^#([0-9a-f]{6})$/i.exec(hex.trim());
  if (!match) throw new Error(`invalid hex color: ${hex}`);
  const value = match[1];
  return [0, 2, 4].map((index) => parseInt(value.slice(index, index + 2), 16) / 255) as [number, number, number];
}

function channelToHex(value: number): string {
  return Math.round(Math.min(1, Math.max(0, value)) * 255).toString(16).padStart(2, "0");
}

export function mixHex(from: string, toward: string, amount: number): string {
  const a = rgb(from);
  const b = rgb(toward);
  return `#${a.map((channel, index) => channelToHex(channel + (b[index] - channel) * amount)).join("")}`;
}

function linearize(channel: number): number {
  return channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4;
}

export function relativeLuminance(hex: string): number {
  const [r, g, b] = rgb(hex).map(linearize);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

export function contrastRatio(first: string, second: string): number {
  const [high, low] = [relativeLuminance(first), relativeLuminance(second)].sort((a, b) => b - a);
  return (high + 0.05) / (low + 0.05);
}

function accessibleAccent(theme: ThemeDefinition, bg: string, fallback: string): string {
  const candidates = [theme.accent, theme.accent2, theme.highlight].filter((color): color is string => Boolean(color));
  return candidates.find((color) => contrastRatio(color, bg) >= 4.5) ?? fallback;
}

function mutedFor(text: string, bg: string): string {
  // Use the lightest mutation of the text color that still reads as body text.
  // Binary search keeps the muted color as muted as possible without dipping
  // below WCAG AA for normal text.
  let low = 0;
  let high = 0.65;
  for (let i = 0; i < 24; i += 1) {
    const mid = (low + high) / 2;
    if (contrastRatio(mixHex(text, bg, mid), bg) >= 4.5) low = mid;
    else high = mid;
  }
  return mixHex(text, bg, low);
}

export function tokensForMode(theme: ThemeDefinition, mode: ThemeMode): ThemeModeTokens {
  const bg = mode === "light" ? theme.paper : theme.ink;
  const text = mode === "light" ? theme.ink : theme.paper;
  const accentFallback = text;
  const accent = accessibleAccent(theme, bg, accentFallback);
  return {
    bg,
    surface: mixHex(bg, text, mode === "light" ? 0.035 : 0.07),
    text,
    muted: mutedFor(text, bg),
    accent,
    // accent is only accepted when the mode background is AA-legible on it;
    // the ink/paper fallback keeps that invariant as well.
    onAccent: bg,
    border: mixHex(bg, text, mode === "light" ? 0.16 : 0.24),
  };
}

export function themeTokens(theme: ThemeDefinition): ThemeTokens {
  return { light: tokensForMode(theme, "light"), dark: tokensForMode(theme, "dark") };
}

export function getThemeKey(): string {
  const configured = process.env.SITE_THEME ?? import.meta.env?.SITE_THEME;
  return configured && configured in catalog.themes ? configured : catalog.default;
}

export function getTheme(key = getThemeKey()): ThemeDefinition {
  return catalog.themes[key] ?? catalog.themes[catalog.default];
}

const colorNames = ["bg", "surface", "text", "muted", "accent", "on-accent", "border"] as const;
const tokenKeys = {
  bg: "bg",
  surface: "surface",
  text: "text",
  muted: "muted",
  accent: "accent",
  "on-accent": "onAccent",
  border: "border",
} as const;

export function themeCss(theme = getTheme()): string {
  const tokens = themeTokens(theme);
  const lines: string[] = [":root {"];
  for (const mode of ["light", "dark"] as const) {
    for (const name of colorNames) {
      lines.push(`  --color-${name}-${mode}: ${tokens[mode][tokenKeys[name]]};`);
    }
  }
  for (const name of colorNames) lines.push(`  --color-${name}: var(--color-${name}-light);`);
  lines.push(
    `  --font-heading: ${theme.heading === "serif" ? serif : sans};`,
    `  --font-body: ${sans};`,
    "  --font-mono: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;",
    "  --space-1: 0.25rem;",
    "  --space-2: 0.5rem;",
    "  --space-3: 0.75rem;",
    "  --space-4: 1rem;",
    "  --space-5: 1.5rem;",
    "  --space-6: 2rem;",
    "  --space-7: 3rem;",
    "  --space-8: 4rem;",
    "  --radius-1: 0.375rem;",
    "  --radius-2: 0.75rem;",
    "  --radius-pill: 999px;",
    "}",
    "",
    "@media (prefers-color-scheme: dark) {",
    "  :root {",
  );
  for (const name of colorNames) lines.push(`    --color-${name}: var(--color-${name}-dark);`);
  lines.push(
    "  }",
    "}",
    "",
    "@supports (color: light-dark(#fff, #000)) {",
    "  :root {",
  );
  for (const name of colorNames) lines.push(`    --color-${name}: light-dark(var(--color-${name}-light), var(--color-${name}-dark));`);
  lines.push(
    "  }",
    "}",
    "",
    "/* Manual color-scheme overrides, including browsers without light-dark(). */",
    ':root:has(> head > meta[name="color-scheme"][content="dark"]) {',
  );
  for (const name of colorNames) lines.push(`  --color-${name}: var(--color-${name}-dark);`);
  lines.push(
    "}",
    "",
    ':root:has(> head > meta[name="color-scheme"][content="light"]) {',
  );
  for (const name of colorNames) lines.push(`  --color-${name}: var(--color-${name}-light);`);
  lines.push("}");
  return lines.join("\n");
}

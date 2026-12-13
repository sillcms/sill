// Theme tokens become CSS custom properties here, with media-query and
// manual-override fallbacks for browsers without light-dark().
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

const sans = 'ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif';

function rgb(hex: string): [number, number, number] {
  const value = hex.trim();
  if (!/^#[0-9a-f]{6}$/i.test(value)) throw new Error(`invalid hex color: ${hex}`);
  return [1, 3, 5].map((index) => parseInt(value.slice(index, index + 2), 16) / 255) as [number, number, number];
}

function linearize(channel: number): number {
  return channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4;
}

export function relativeLuminance(hex: string): number {
  const [r, g, b] = rgb(hex);
  return 0.2126 * linearize(r) + 0.7152 * linearize(g) + 0.0722 * linearize(b);
}

export function contrastRatio(first: string, second: string): number {
  const firstLuminance = relativeLuminance(first);
  const secondLuminance = relativeLuminance(second);
  const high = Math.max(firstLuminance, secondLuminance);
  const low = Math.min(firstLuminance, secondLuminance);
  return (high + 0.05) / (low + 0.05);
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

export function themeCss(tokens: ThemeTokens): string {
  const lines: string[] = [":root {"];
  for (const mode of ["light", "dark"] as const) {
    for (const name of colorNames) {
      lines.push(`  --color-${name}-${mode}: ${tokens[mode][tokenKeys[name]]};`);
    }
  }
  for (const name of colorNames) lines.push(`  --color-${name}: var(--color-${name}-light);`);
  lines.push(
    `  --font-heading: ${sans};`,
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

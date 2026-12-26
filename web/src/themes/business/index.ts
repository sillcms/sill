import Layout from "./Layout.astro";
import Entry from "./singular.astro";
import List from "./archive.astro";
import NotFound from "./404.astro";
import Search from "./search.astro";
import type { ThemeOption } from "../../lib/theme-options";
import { tokens } from "./tokens";

export const meta = {
  key: "business",
  name: "Business",
  description: "A confident company website with a home hero, content sections and a card-based blog.",
} as const;

export const options: readonly ThemeOption[] = [
  {
    key: "accent",
    type: "color",
    label: "Accent colour",
    description: "Links, buttons and highlights. Dark mode uses a lighter shade of it.",
  },
  {
    key: "logo",
    type: "image",
    label: "Logo",
    description: "Shown in the header instead of the square mark and the site name, on light and dark backgrounds.",
  },
  {
    key: "opening_hours",
    type: "text",
    label: "Opening hours",
    description: "Shown in the footer of every page, the same text in every language. Line breaks are kept.",
    maxLength: 300,
  },
];

export { Entry, Layout, List, Search, NotFound, tokens };

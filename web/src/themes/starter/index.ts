import EntryComponent from "./singular.astro";
import LayoutComponent from "./Layout.astro";
import ListComponent from "./archive.astro";
import NotFoundComponent from "./404.astro";
import SearchComponent from "./search.astro";
import type { ThemeOption } from "../../lib/theme-options";

export const meta = {
  key: "starter",
  name: "Starter",
  description: "A clean, minimal blog or site, and the reference theme other themes copy.",
};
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
    description: "Shown in the header instead of the site name, on light and dark backgrounds.",
  },
];
export { tokens } from "./tokens";
export const Layout = LayoutComponent;
export const Entry = EntryComponent;
export const List = ListComponent;
export const Search = SearchComponent;
export const NotFound = NotFoundComponent;

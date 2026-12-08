import EntryComponent from "./singular.astro";
import LayoutComponent from "./Layout.astro";
import ListComponent from "./archive.astro";
import NotFoundComponent from "./404.astro";
import SearchComponent from "./search.astro";

export const meta = {
  key: "starter",
  name: "Starter",
  description: "A clean, minimal blog or site, and the reference theme other themes copy.",
};
export { tokens } from "./tokens";
export const Layout = LayoutComponent;
export const Entry = EntryComponent;
export const List = ListComponent;
export const Search = SearchComponent;
export const NotFound = NotFoundComponent;

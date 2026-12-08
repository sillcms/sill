import EntryComponent from "./Entry.astro";
import LayoutComponent from "./Layout.astro";
import ListComponent from "./List.astro";
import NotFoundComponent from "./NotFound.astro";

export const meta = {
  key: "starter",
  name: "Starter",
  description: "A clean, minimal blog or site, and the reference theme other themes copy.",
};
export { tokens } from "./tokens";
export const Layout = LayoutComponent;
export const Entry = EntryComponent;
export const List = ListComponent;
export const NotFound = NotFoundComponent;

import Layout from "./Layout.astro";
import Entry from "./Entry.astro";
import List from "./List.astro";
import NotFound from "./NotFound.astro";
import { tokens } from "./tokens";

export const meta = {
  key: "business",
  name: "Business",
  description: "A confident company website with a home hero, content sections and a card-based blog.",
} as const;

export { Entry, Layout, List, NotFound, tokens };

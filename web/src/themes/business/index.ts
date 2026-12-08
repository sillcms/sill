import Layout from "./Layout.astro";
import Entry from "./singular.astro";
import List from "./archive.astro";
import NotFound from "./404.astro";
import Search from "./search.astro";
import { tokens } from "./tokens";

export const meta = {
  key: "business",
  name: "Business",
  description: "A confident company website with a home hero, content sections and a card-based blog.",
} as const;

export { Entry, Layout, List, Search, NotFound, tokens };

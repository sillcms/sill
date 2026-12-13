import Layout from "./Layout.astro";
import Entry from "./singular.astro";
import List from "./archive.astro";
import NotFound from "./404.astro";
import Search from "./search.astro";
import { tokens } from "./tokens";

export const meta = {
  key: "twentytwentyfive",
  name: "Twenty Twenty-Five",
  description: "A quiet, type-led blog after WordPress's Twenty Twenty-Five: Manrope text, a narrow reading column and wide feature images.",
} as const;

export { Entry, Layout, List, Search, NotFound, tokens };

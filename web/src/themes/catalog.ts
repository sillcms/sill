import { catalogTheme } from "../lib/theme-options";
import { themes } from "./index";

/** The file the API embeds. catalog.test.ts fails while it differs from the themes. */
export const catalogPath = new URL("../../../api/internal/themes/themes.json", import.meta.url);

export function catalogJson(): string {
  return `${JSON.stringify(Object.values(themes).map(catalogTheme), null, 2)}\n`;
}

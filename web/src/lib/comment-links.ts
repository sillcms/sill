import type { ContentType, Entry, SiteSettings } from "./cms";

// visitorCommentFormPath is the one place that decides whether a rendered
// entry may link the form. Static output links the configured interactive
// origin; without one the form endpoint does not exist.
export function visitorCommentFormPath(
  entry: Pick<Entry, "id" | "type"> & { comments_closed?: boolean },
  settings: Pick<SiteSettings, "comments">,
  typeDef: Pick<ContentType, "url_pattern"> | undefined,
  staticOutput: boolean,
): string | undefined {
  if (entry.comments_closed || !typeDef?.url_pattern.includes("{slug}")) return undefined;
  const comments = settings.comments;
  if (!comments?.enabled || !comments.types.includes(entry.type)) return undefined;
  if (staticOutput) {
    const origin = process.env.PUBLIC_INTERACTIVE_ORIGIN;
    return origin ? `${origin}/_comments/${entry.id}/new` : undefined;
  }
  return `/_comments/${entry.id}/new`;
}

// commentEntryHref is the entry link a form shows only when it is served at
// the separate interactive origin; siteURL keeps it off that origin.
export function commentEntryHref(path: string, siteURL: string | undefined): string | undefined {
  if (!process.env.PUBLIC_INTERACTIVE_ORIGIN || !path || !siteURL) return undefined;
  return new URL(path, siteURL).href;
}

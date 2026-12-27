import type { ContentType, Entry, SiteSettings } from "./cms";

// visitorCommentFormPath is the one place that decides whether a rendered
// entry may link the form. Static output never does: without the front door
// the form endpoint does not exist.
export function visitorCommentFormPath(
  entry: Pick<Entry, "id" | "type"> & { comments_closed?: boolean },
  settings: Pick<SiteSettings, "comments">,
  typeDef: Pick<ContentType, "url_pattern"> | undefined,
  staticOutput: boolean,
): string | undefined {
  if (staticOutput || entry.comments_closed || !typeDef?.url_pattern.includes("{slug}")) return undefined;
  const comments = settings.comments;
  if (!comments?.enabled || !comments.types.includes(entry.type)) return undefined;
  return `/_comments/${entry.id}/new`;
}

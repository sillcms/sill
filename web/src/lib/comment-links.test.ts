import { expect, test } from "bun:test";
import { visitorCommentFormPath } from "./comment-links";

const entry = { id: "00000000-0000-4000-8000-000000000001", type: "post" };
const typeDef = { url_pattern: "/blog/{slug}" };
const settings = { comments: { enabled: true, types: ["post"] } };

test("the form link appears only for an open entry of an enabled type with pages", () => {
  expect(visitorCommentFormPath(entry, settings, typeDef, false)).toBe(`/_comments/${entry.id}/new`);
  expect(visitorCommentFormPath({ ...entry, comments_closed: true }, settings, typeDef, false)).toBeUndefined();
  expect(visitorCommentFormPath(entry, { comments: { enabled: false, types: ["post"] } }, typeDef, false)).toBeUndefined();
  expect(visitorCommentFormPath(entry, { comments: { enabled: true, types: ["page"] } }, typeDef, false)).toBeUndefined();
  expect(visitorCommentFormPath(entry, settings, { url_pattern: "" }, false)).toBeUndefined();
  expect(visitorCommentFormPath(entry, settings, typeDef, true)).toBeUndefined();
});

test("static output links the configured interactive origin and live output stays relative", () => {
  const saved = process.env.PUBLIC_INTERACTIVE_ORIGIN;
  process.env.PUBLIC_INTERACTIVE_ORIGIN = "https://forms.example";
  try {
    expect(visitorCommentFormPath(entry, settings, typeDef, true)).toBe(`https://forms.example/_comments/${entry.id}/new`);
    expect(visitorCommentFormPath(entry, settings, typeDef, false)).toBe(`/_comments/${entry.id}/new`);
    expect(visitorCommentFormPath({ ...entry, comments_closed: true }, settings, typeDef, true)).toBeUndefined();
    expect(visitorCommentFormPath(entry, { comments: { enabled: false, types: ["post"] } }, typeDef, true)).toBeUndefined();
    expect(visitorCommentFormPath(entry, settings, { url_pattern: "" }, true)).toBeUndefined();
    delete process.env.PUBLIC_INTERACTIVE_ORIGIN;
    expect(visitorCommentFormPath(entry, settings, typeDef, true)).toBeUndefined();
  } finally {
    if (saved === undefined) delete process.env.PUBLIC_INTERACTIVE_ORIGIN;
    else process.env.PUBLIC_INTERACTIVE_ORIGIN = saved;
  }
});

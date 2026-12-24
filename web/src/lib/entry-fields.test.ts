import { expect, test } from "bun:test";
import { modelWithEvent, textField } from "../../test/content-model";
import { displayFields, fieldValue } from "./entry-fields";

const venue = { ...textField("venue", "Venue"), required: true };
const starts = { ...textField("starts_on", "Starts on"), kind: "date" as const };
const secret = { ...textField("secret", "Secret"), admin_only: true };

test("displayFields lists public field values in declaration order and omits missing and admin-only values", () => {
  const typeDef = modelWithEvent([venue, starts, secret]).types.find((type) => type.key === "event");
  const shown = displayFields({ fields: { venue: "Vitus", starts_on: "2027-06-01", secret: "hidden" } }, typeDef, "en");
  expect(shown.map((field) => field.key)).toEqual(["venue", "starts_on"]);
  expect(shown[0]?.text).toBe("Vitus");
  expect(displayFields({ fields: {} }, typeDef, "en")).toEqual([]);
});

test("fieldValue returns a value typed by its declared kind and never an admin-only one", () => {
  const typeDef = modelWithEvent([venue, secret]).types.find((type) => type.key === "event");
  const value: string | undefined = fieldValue({ fields: { venue: "Vitus", secret: "hidden" } }, typeDef, "venue", "text");
  expect(value).toBe("Vitus");
  expect(fieldValue({ fields: { secret: "hidden" } }, typeDef, "secret", "text")).toBeUndefined();
  expect(fieldValue({ fields: { venue: "Vitus" } }, typeDef, "venue", "number")).toBeUndefined();
});

test("a choice shows its label, and a stored value that is no longer an option shows as written", () => {
  const options = [{ value: "low", label: "Beginner" }, { value: "high", label: "Expert" }];
  const level = { ...textField("level", "Level"), kind: "select" as const, options };
  const levels = { ...textField("levels", "Levels"), kind: "multiselect" as const, options };
  const typeDef = modelWithEvent([level, levels]).types.find((type) => type.key === "event");
  expect(displayFields({ fields: { level: "low", levels: ["high", "gone"] } }, typeDef, "en").map((field) => field.text)).toEqual(["Beginner", "Expert, gone"]);
});

test("a date is the stored day and a time is in UTC, whatever zone the server runs in", () => {
  const opens = { ...textField("opens_at", "Opens at"), kind: "datetime" as const };
  const typeDef = modelWithEvent([starts, opens]).types.find((type) => type.key === "event");
  const zone = process.env.TZ;
  process.env.TZ = "America/New_York";
  try {
    const shown = displayFields({ fields: { starts_on: "2027-06-01", opens_at: "2027-06-01T02:30:00Z" } }, typeDef, "en").map((field) => field.text);
    expect(shown).toEqual(["June 1, 2027", "June 1, 2027 at 2:30 AM UTC"]);
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
  expect(displayFields({ fields: { starts_on: "soon" } }, typeDef, "en")[0]?.text).toBe("soon");
});

test("displayFields leaves out media and reference ids", () => {
  const poster = { ...textField("poster", "Poster"), kind: "media" as const };
  const speakers = { ...textField("speakers", "Speakers"), kind: "reference" as const, multiple: true };
  const typeDef = modelWithEvent([poster, speakers]).types.find((type) => type.key === "event");
  const id = "7d1f0f0e-52c5-4c59-9a53-0f3a4a4b9f10";
  expect(displayFields({ fields: { poster: id, speakers: [id] } }, typeDef, "en")).toEqual([]);
  expect(fieldValue({ fields: { speakers: [id] } }, typeDef, "speakers", "reference")).toEqual([id]);
});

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

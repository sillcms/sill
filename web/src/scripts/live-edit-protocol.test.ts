import { describe, expect, test } from "bun:test";
import { adminOriginFrom, frameMessage, parseAdminMessage } from "./live-edit-protocol";
import { fieldName, sectionName } from "./live-edit";

const parent = {};
const expected = { origin: "https://admin.example", source: parent };
const select = { sill: "live-edit", v: 1, type: "select", key: "hero", edit: true };

describe("parseAdminMessage", () => {
  test("accepts a select from the admin window and origin", () => {
    expect(parseAdminMessage({ origin: expected.origin, source: parent, data: select }, expected)).toEqual({ type: "select", key: "hero", edit: true });
    expect(parseAdminMessage({ origin: expected.origin, source: parent, data: { ...select, key: null } }, expected)).toEqual({ type: "select", key: null, edit: true });
  });

  test("ignores a message from another origin or window", () => {
    expect(parseAdminMessage({ origin: "https://evil.example", source: parent, data: select }, expected)).toBeNull();
    expect(parseAdminMessage({ origin: expected.origin, source: {}, data: select }, expected)).toBeNull();
  });

  test("ignores an unknown protocol, version, type or shape", () => {
    const parse = (data: unknown) => parseAdminMessage({ origin: expected.origin, source: parent, data }, expected);
    expect(parse({ ...select, v: 2 })).toBeNull();
    expect(parse({ ...select, sill: "other" })).toBeNull();
    expect(parse({ ...select, type: "action" })).toBeNull();
    expect(parse({ ...select, edit: "yes" })).toBeNull();
    expect(parse({ ...select, key: 3 })).toBeNull();
    expect(parse({ ...select, key: "" })).toBeNull();
    expect(parse("sill:live-preview:reload")).toBeNull();
    expect(parse(null)).toBeNull();
  });
});

describe("adminOriginFrom", () => {
  test("reads an http(s) origin from the frame's hash", () => {
    expect(adminOriginFrom(`#sill-admin=${encodeURIComponent("https://admin.example")}`)).toBe("https://admin.example");
    expect(adminOriginFrom("#sill-admin=http%3A%2F%2Flocalhost%3A5173")).toBe("http://localhost:5173");
  });

  test("gives null for a missing or non-http origin", () => {
    expect(adminOriginFrom("")).toBeNull();
    expect(adminOriginFrom("#sill-admin=javascript%3Aalert(1)")).toBeNull();
    expect(adminOriginFrom("#sill-admin=not a url")).toBeNull();
  });
});

test("frame messages carry the protocol name and version", () => {
  expect(frameMessage({ type: "action", action: "up", key: "hero" })).toEqual({ sill: "live-edit", v: 1, type: "action", action: "up", key: "hero" });
});

test("names read as words", () => {
  expect(fieldName("cards.1.title")).toBe("Card 2 title");
  expect(fieldName("heading")).toBe("Heading");
  expect(fieldName("rows.0.cells.2.text")).toBe("Row 1 cell 3 text");
  expect(sectionName("sectionCta")).toBe("Call to action");
  expect(sectionName("sectionUnknown")).toBe("Section");
});

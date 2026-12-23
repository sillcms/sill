import { describe, expect, test } from "bun:test";
import { adminOriginFrom, frameMessage, historyStep, parseAdminMessage, tokenFrom } from "./live-edit-protocol";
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

  test("accepts a field's text, and nothing without a section, a field and text", () => {
    const parse = (data: unknown) => parseAdminMessage({ origin: expected.origin, source: parent, data }, expected);
    const session = "a".repeat(32);
    const edit = { type: "edit-text" as const, key: "hero", field: "heading", text: "Hi", session };
    const set = { type: "set-text" as const, key: "hero", field: "heading", text: "Hi" };
    const answer = { ...set, answers: { session, n: 0 } };
    expect(parse({ sill: "live-edit", v: 1, ...edit, session: undefined })).toBeNull();
    for (const answers of [null, {}, { session }, { session, n: -1 }, { session, n: "1" }, { session: "x", n: 1 }]) expect(parse({ sill: "live-edit", v: 1, ...set, answers })).toBeNull();
    for (const sent of [edit, set, answer]) {
      const message = { sill: "live-edit", v: 1, ...sent };
      expect(parse(message)).toEqual(sent);
      expect(parse({ ...message, text: 1 })).toBeNull();
      expect(parse({ ...message, field: "" })).toBeNull();
      expect(parse({ ...message, key: null })).toBeNull();
    }
  });

  test("accepts a reload request from the admin", () => {
    expect(parseAdminMessage({ origin: expected.origin, source: parent, data: { sill: "live-edit", v: 1, type: "reload" } }, expected)).toEqual({ type: "reload" });
    expect(parseAdminMessage({ origin: "https://evil.example", source: parent, data: { sill: "live-edit", v: 1, type: "reload" } }, expected)).toBeNull();
  });

  test("accepts a swap naming one section, and nothing else", () => {
    const swap = { sill: "live-edit", v: 1, type: "swap", key: "hero" };
    const parse = (data: unknown, origin = expected.origin) => parseAdminMessage({ origin, source: parent, data }, expected);
    expect(parse(swap)).toEqual({ type: "swap", key: "hero" });
    expect(parse(swap, "https://evil.example")).toBeNull();
    expect(parse({ ...swap, key: "" })).toBeNull();
    expect(parse({ ...swap, key: null })).toBeNull();
    expect(parse({ ...swap, key: "k".repeat(101) })).toBeNull();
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

const TOKEN = "0123456789abcdef0123456789abcdef";

describe("tokenFrom", () => {
  test("reads the token from the frame's hash", () => {
    expect(tokenFrom(`#sill-admin=http%3A%2F%2Flocalhost%3A5173&sill-token=${TOKEN}`)).toBe(TOKEN);
    expect(tokenFrom(`#sill-token=${TOKEN}&sill-admin=x`)).toBe(TOKEN);
  });

  test("gives null for a missing or malformed token", () => {
    expect(tokenFrom("#sill-admin=http%3A%2F%2Flocalhost%3A5173")).toBeNull();
    expect(tokenFrom("#sill-token=abc")).toBeNull();
    expect(tokenFrom(`#sill-token=${TOKEN}0`)).toBeNull();
    expect(tokenFrom(`#sill-token=${TOKEN.toUpperCase()}`)).toBeNull();
    expect(tokenFrom(`#x-sill-token=${TOKEN}`)).toBeNull();
  });
});

test("frame messages carry the protocol name, version and token", () => {
  expect(frameMessage({ type: "action", action: "up", key: "hero" }, TOKEN)).toEqual({ sill: "live-edit", v: 1, token: TOKEN, type: "action", action: "up", key: "hero" });
});

test("the undo and redo shortcuts, on any keyboard layout", () => {
  const press = { key: "", code: "", ctrlKey: true, metaKey: false, altKey: false, shiftKey: false, isComposing: false };
  expect(historyStep({ ...press, key: "z", code: "KeyZ" })).toBe("undo");
  expect(historyStep({ ...press, ctrlKey: false, metaKey: true, shiftKey: true, key: "Z", code: "KeyZ" })).toBe("redo");
  expect(historyStep({ ...press, key: "y", code: "KeyY" })).toBe("redo");
  expect(historyStep({ ...press, key: "ז", code: "KeyZ" })).toBe("undo");
  // The key in Z's place on a French keyboard.
  expect(historyStep({ ...press, key: "w", code: "KeyZ" })).toBeNull();
  expect(historyStep({ ...press, ctrlKey: false, key: "z", code: "KeyZ" })).toBeNull();
  expect(historyStep({ ...press, altKey: true, key: "z", code: "KeyZ" })).toBeNull();
});

test("names read as words", () => {
  expect(fieldName("cards.1.title")).toBe("Card 2 title");
  expect(fieldName("heading")).toBe("Heading");
  expect(fieldName("rows.0.cells.2.text")).toBe("Row 1 cell 3 text");
  expect(sectionName("sectionCta")).toBe("Call to action");
  expect(sectionName("sectionUnknown")).toBe("Section");
});

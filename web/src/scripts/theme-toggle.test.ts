import { describe, expect, test } from "bun:test";
import { parseScheme, toggledScheme } from "./theme-toggle";

describe("parseScheme", () => {
  test("accepts only light and dark", () => {
    expect(parseScheme("light")).toBe("light");
    expect(parseScheme("dark")).toBe("dark");
    expect(parseScheme("light dark")).toBeNull();
    expect(parseScheme("")).toBeNull();
    expect(parseScheme(null)).toBeNull();
  });
});

describe("toggledScheme", () => {
  test("following a light system, a toggle stores dark", () => {
    expect(toggledScheme("light dark", false)).toBe("dark");
  });

  test("following a dark system, a toggle stores light", () => {
    expect(toggledScheme("light dark", true)).toBe("light");
  });

  test("toggling back to the system scheme clears the stored choice", () => {
    expect(toggledScheme("dark", false)).toBeNull();
    expect(toggledScheme("light", true)).toBeNull();
  });

  test("an explicit choice against the system flips to the other explicit choice", () => {
    expect(toggledScheme("light", false)).toBe("dark");
    expect(toggledScheme("dark", true)).toBe("light");
  });
});

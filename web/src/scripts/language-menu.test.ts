import { describe, expect, test } from "bun:test";
import { fallbackPosition, focusIndex } from "./language-menu";

describe("focusIndex", () => {
  test("arrows move and wrap around", () => {
    expect(focusIndex("ArrowDown", 0, 3)).toBe(1);
    expect(focusIndex("ArrowDown", 2, 3)).toBe(0);
    expect(focusIndex("ArrowUp", 1, 3)).toBe(0);
    expect(focusIndex("ArrowUp", 0, 3)).toBe(2);
  });

  test("Home and End jump to the ends", () => {
    expect(focusIndex("Home", 2, 3)).toBe(0);
    expect(focusIndex("End", 0, 3)).toBe(2);
  });

  test("other keys are not handled", () => {
    expect(focusIndex("ArrowLeft", 1, 3)).toBeNull();
    expect(focusIndex("a", 1, 3)).toBeNull();
  });
});

describe("fallbackPosition", () => {
  test("opens below the trigger when it fits", () => {
    expect(fallbackPosition({ top: 10, bottom: 50, left: 100 }, 160, 120, 1000, 800)).toEqual({ top: 58, left: 100 });
  });

  test("flips above when there is room only above", () => {
    expect(fallbackPosition({ top: 700, bottom: 740, left: 100 }, 160, 120, 1000, 800)).toEqual({ top: 572, left: 100 });
  });

  test("stays below when it fits neither way", () => {
    expect(fallbackPosition({ top: 50, bottom: 90, left: 100 }, 160, 760, 1000, 800).top).toBe(98);
  });

  test("keeps the menu inside the viewport horizontally", () => {
    expect(fallbackPosition({ top: 10, bottom: 50, left: 950 }, 160, 120, 1000, 800).left).toBe(832);
    expect(fallbackPosition({ top: 10, bottom: 50, left: 2 }, 160, 120, 1000, 800).left).toBe(8);
  });
});

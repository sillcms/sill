import { expect, test } from "bun:test";
import { beaconBody, beaconReferrer } from "./not-found-beacon";

test("the body carries the missing path and the referrer", () => {
  expect(JSON.parse(beaconBody("/old-post/", "https://news.example/item"))).toEqual({
    path: "/old-post/",
    referrer: "https://news.example/item",
  });
});

test("the referrer keeps only its origin and path, at most 512 characters", () => {
  expect(beaconReferrer("https://news.example/item?id=1&utm=x#top")).toBe("https://news.example/item");
  expect(beaconReferrer(`https://news.example/${"a".repeat(2000)}`)).toHaveLength(512);
  expect(beaconReferrer("")).toBe("");
});

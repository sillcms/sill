import { expect, test } from "bun:test";
import { beaconBody } from "./not-found-beacon";

test("the body carries the missing path and the referrer", () => {
  expect(JSON.parse(beaconBody("/old-post/", "https://news.example/item"))).toEqual({
    path: "/old-post/",
    referrer: "https://news.example/item",
  });
});

import { expect, test } from "bun:test";
import { notFoundBeaconURL } from "./not-found-beacon";

test("a static export with an http(s) URL gets the beacon", () => {
  expect(notFoundBeaconURL(true, "https://cms.example/api/public/v1/not-found")).toBe(
    "https://cms.example/api/public/v1/not-found",
  );
});

test("server output never sends a beacon", () => {
  expect(notFoundBeaconURL(false, "https://cms.example/api/public/v1/not-found")).toBeUndefined();
});

test("a missing, relative or non-http URL turns the beacon off", () => {
  expect(notFoundBeaconURL(true, undefined)).toBeUndefined();
  expect(notFoundBeaconURL(true, "/api/public/v1/not-found")).toBeUndefined();
  expect(notFoundBeaconURL(true, "javascript:alert(1)")).toBeUndefined();
});

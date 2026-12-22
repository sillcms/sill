import { expect, test } from "bun:test";
import { astroDevServerReady } from "./astro-dev-server";

test("astroDevServerReady fails when Astro's readiness hook is missing", async () => {
  await expect(astroDevServerReady({})).rejects.toThrow("astro.devServerAppReady");
});

test("astroDevServerReady waits for Astro's readiness hook", async () => {
  let settled = false;
  const server = {};
  Reflect.set(server, Symbol.for("astro.devServerAppReady"), Promise.resolve().then(() => { settled = true; }));
  await astroDevServerReady(server);
  expect(settled).toBe(true);
});

import { expect, test } from "bun:test";
import { astroDevServerReady } from "./astro-dev-server";

test("astroDevServerReady fails when Astro's readiness hook is missing", async () => {
  await expect(astroDevServerReady({})).rejects.toThrow("astro.devServerAppReady");
});

test("astroDevServerReady waits for Astro's readiness hook", async () => {
  const ready = Promise.withResolvers<void>();
  const server = {};
  Reflect.set(server, Symbol.for("astro.devServerAppReady"), ready.promise);
  let returned = false;
  const waiting = astroDevServerReady(server).then(() => { returned = true; });
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(returned).toBe(false);
  ready.resolve();
  await waiting;
  expect(returned).toBe(true);
});

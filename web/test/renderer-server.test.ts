import { createServer } from "node:http";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, test } from "bun:test";
import { startRenderer, waitForServer } from "./renderer-server";

test("waitForServer reports a renderer stopped by a signal", async () => {
  const failure = await waitForServer("http://127.0.0.1:1/", { exitCode: null, signalCode: "SIGTERM" }).then(
    () => "",
    (error: unknown) => String(error),
  );
  expect(failure).toContain("renderer exited with SIGTERM");
});

async function listeningPort() {
  const probe = createServer();
  await new Promise<void>((resolve) => probe.listen(0, "127.0.0.1", resolve));
  const address = probe.address();
  if (!address || typeof address === "string") throw new Error("no probe port");
  const port = address.port;
  await new Promise<void>((resolve) => probe.close(() => resolve()));
  return port;
}

test("startRenderer waits for close before reading a stopped renderer's error", async () => {
  const dir = mkdtempSync(join(tmpdir(), "renderer-server-close-"));
  const entry = join(dir, "entry.mjs");
  writeFileSync(entry, `import { spawn } from "node:child_process";
const grandchild = spawn(process.execPath, ["-e", "setTimeout(() => console.error('renderer failure marker'), 250)"], {
  stdio: ["ignore", "inherit", "inherit"],
});
grandchild.unref();
process.exit(1);
`);
  try {
    const error = await startRenderer(entry, { cwd: dir, env: { ...process.env }, ports: [await listeningPort()] }).then(
      () => "",
      (failure: unknown) => String(failure),
    );
    expect(error).toContain("renderer failure marker");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("startRenderer bounds the wait for pipes a descendant inherits", async () => {
  const dir = mkdtempSync(join(tmpdir(), "renderer-server-pipes-"));
  const entry = join(dir, "entry.mjs");
  writeFileSync(entry, `import { spawn } from "node:child_process";
const grandchild = spawn(process.execPath, ["-e", "setTimeout(() => {}, 10000)"], {
  stdio: ["ignore", "inherit", "inherit"],
});
grandchild.unref();
process.exit(1);
`);
  try {
    const startedAt = Date.now();
    const error = await startRenderer(entry, { cwd: dir, env: { ...process.env }, ports: [await listeningPort()] }).then(
      () => "",
      (failure: unknown) => String(failure),
    );
    expect(error).toContain("renderer exited with 1");
    expect(Date.now() - startedAt).toBeLessThan(6000);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("startRenderer tries the next port when one is taken before the renderer starts", async () => {
  const dir = mkdtempSync(join(tmpdir(), "renderer-server-"));
  const entry = join(dir, "entry.mjs");
  writeFileSync(entry, `import { createServer } from "node:http";
const server = createServer((request, response) => response.end("ok"));
setTimeout(() => server.listen(Number(process.env.PORT), "127.0.0.1"), 300);
`);
  const blocker = createServer((_request, response) => response.end("busy"));
  await new Promise<void>((resolve) => blocker.listen(0, "127.0.0.1", resolve));
  const blockedAddress = blocker.address();
  if (!blockedAddress || typeof blockedAddress === "string") throw new Error("no blocked port");
  const free = await listeningPort();
  let started: Awaited<ReturnType<typeof startRenderer>> | undefined;
  try {
    started = await startRenderer(entry, { cwd: dir, env: { ...process.env }, ports: [blockedAddress.port, free] });
    expect(started.port).toBe(free);
    const response = await fetch(`http://127.0.0.1:${started.port}/`);
    expect(await response.text()).toBe("ok");
  } finally {
    started?.child.kill();
    blocker.close();
    rmSync(dir, { recursive: true, force: true });
  }
});

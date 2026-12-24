import { spawn, type ChildProcess } from "node:child_process";
import { createServer } from "node:net";

// A random port can already be taken, and the renderer then exits before it answers.
export async function freePort(): Promise<number> {
  const probe = createServer();
  await new Promise<void>((resolve) => probe.listen(0, "127.0.0.1", resolve));
  const address = probe.address();
  if (!address || typeof address === "string") throw new Error("no free port");
  const port = address.port;
  await new Promise<void>((resolve) => probe.close(() => resolve()));
  return port;
}

export type StartedRenderer = { port: number; child: ChildProcess };

function randomPort(): number {
  return 20000 + Math.floor(Math.random() * 20000);
}

// Loaded into the renderer so it names the port it listens on. An answer on the
// port is not proof: another server may hold it while the renderer still starts.
const announceListen = `data:text/javascript,${encodeURIComponent(`
import { Server } from "node:net";
const emit = Server.prototype.emit;
Server.prototype.emit = function (name, ...args) {
  if (name === "listening") console.log("renderer-listening " + this.address().port);
  return emit.call(this, name, ...args);
};`)}`;

// Starts a renderer on a free loopback port. A port can be taken between any
// probe and the child's own listen, so an EADDRINUSE start is retried on
// another port instead of ending the test on a collision.
export async function startRenderer(entry: string, options: { cwd: string; env: NodeJS.ProcessEnv; ports?: number[] }): Promise<StartedRenderer> {
  let lastError: unknown;
  for (let attempt = 0; attempt < 5; attempt++) {
    const port = options.ports?.[attempt] ?? randomPort();
    const child = spawn("node", ["--import", announceListen, entry], {
      cwd: options.cwd,
      env: { ...options.env, HOST: "127.0.0.1", PORT: String(port) },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let output = "";
    child.stdout?.on("data", (data) => (output += String(data)));
    child.stderr?.on("data", (data) => (output += String(data)));
    const closed = new Promise<void>((resolve) => child.once("close", () => resolve()));
    try {
      await waitForServer(`http://127.0.0.1:${port}/`, child, () => output.includes(`renderer-listening ${port}\n`));
      return { port, child };
    } catch (error) {
      // close follows exit after the stdio pipes drain; a descendant that inherits
      // one can keep it open, so the error text wait is bounded.
      if (child.exitCode !== null || child.signalCode) {
        const drainExpired = await Promise.race([
          closed.then(() => false),
          new Promise<boolean>((resolve) => {
            const timer = setTimeout(() => resolve(true), 2000);
            timer.unref();
          }),
        ]);
        if (drainExpired) {
          child.stdout?.destroy();
          child.stderr?.destroy();
        }
      }
      lastError = error;
      if (child.exitCode === null && !child.signalCode) child.kill();
      if (!output.includes("EADDRINUSE")) {
        const message = error instanceof Error ? error.message : String(error);
        throw new Error(output.trim() ? `${message}\n${output.trim()}` : message, { cause: error });
      }
    }
  }
  throw lastError instanceof Error ? lastError : new Error("renderer did not start");
}

export async function waitForServer(
  url: string,
  child: { exitCode: number | null; signalCode?: string | null },
  listening: () => boolean = () => true,
): Promise<void> {
  let lastError: unknown;
  for (let attempt = 0; attempt < 100; attempt++) {
    if (child.exitCode !== null) throw new Error(`renderer exited with ${child.exitCode}`);
    if (child.signalCode) throw new Error(`renderer exited with ${child.signalCode}`);
    try {
      const response = await fetch(url, { signal: AbortSignal.timeout(500) });
      if (response.status && listening()) {
        if (child.exitCode !== null) throw new Error(`renderer exited with ${child.exitCode}`);
        if (child.signalCode) throw new Error(`renderer exited with ${child.signalCode}`);
        return;
      }
    } catch (error) {
      lastError = error;
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw lastError instanceof Error ? lastError : new Error("renderer did not start");
}

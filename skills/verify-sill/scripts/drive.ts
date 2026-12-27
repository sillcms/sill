// Browser and HTTP commands for `vs drive`, run by Node (Bun's WebSocket cannot hold a CDP connection).
// Each call attaches to the stack's long-lived Chromium, acts on its one page and detaches, so the page and
// its session cookie carry over to the next call. Every call appends a redacted line to <evidence>/steps.log.
import { appendFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { evidenceFile, privateDir, redactArgs, redactValue, writePrivate } from "./evidence.ts";
import { totpCode } from "./totp.ts";

const password = "verify-sill-password";

type Run = { api_url: string; site_url: string; admin_url: string; cdp_url: string; evidence: string; tools: string };
type Flags = Record<string, string | true>;

function parse(args: string[]): { pos: string[]; flags: Flags } {
  const pos: string[] = [];
  const flags: Flags = {};
  for (let i = 0; i < args.length; i++) {
    const a = args[i];
    if (!a.startsWith("--")) {
      pos.push(a);
      continue;
    }
    const next = args[i + 1];
    if (next === undefined || next.startsWith("--")) flags[a.slice(2)] = true;
    else {
      flags[a.slice(2)] = next;
      i++;
    }
  }
  return { pos, flags };
}

function str(flags: Flags, name: string): string {
  const v = flags[name];
  if (typeof v !== "string") throw new Error(`--${name} <value> is required`);
  return v;
}

// One session per role, kept in the stack folder: signing in on every command trips the login rate limit.
async function session(run: Run, stackDir: string, role: string): Promise<string> {
  const file = join(stackDir, `session-${role}.txt`);
  if (existsSync(file)) {
    const cookie = readFileSync(file, "utf8");
    const check = await fetch(`${run.api_url}/api/v1/admin/session`, { headers: { cookie } });
    if (check.ok) return cookie;
  }
  const res = await fetch(`${run.api_url}/api/v1/admin/session`, {
    method: "POST",
    headers: { "content-type": "application/json", "x-cms-csrf": "1" },
    body: JSON.stringify({ email: `${role}@verify.test`, password }),
  });
  if (!res.ok) throw new Error(`sign-in as ${role}: ${res.status}${res.status === 429 ? " (login rate limit; wait a minute)" : ""}`);
  // Sign-in also expires a cookie of the same name on an old path; keep only the live one.
  const cookies = (r: Response) =>
    r.headers
      .getSetCookie()
      .filter((c) => !/max-age=0|expires=thu, 01 jan 1970/i.test(c) && !/^[^=]+=;/.test(c))
      .map((c) => c.split(";")[0])
      .join("; ");
  let cookie = cookies(res);
  if (res.status === 202) {
    const secretFile = join(stackDir, "totp-secret.txt");
    if (!existsSync(secretFile)) throw new Error(`sign-in as ${role}: two-step is on, but no setup key was saved`);
    const secret = readFileSync(secretFile, "utf8");
    const finish = () =>
      fetch(`${run.api_url}/api/v1/admin/session/two-factor`, {
        method: "POST",
        headers: { cookie, "content-type": "application/json", "x-cms-csrf": "1" },
        body: JSON.stringify({ code: totpCode(secret) }),
      });
    let complete = await finish();
    if (complete.status === 401) {
      // A UI sign-in or proof may already have used this time step; the server never accepts it twice.
      await new Promise((resolve) => setTimeout(resolve, 30_000 - (Date.now() % 30_000) + 200));
      complete = await finish();
    }
    if (!complete.ok) throw new Error(`two-step sign-in as ${role}: ${complete.status}`);
    cookie = cookies(complete);
  }
  writePrivate(file, cookie);
  return cookie;
}

const usage =
  "commands: open <path> [--as admin|editor|author|signed-out] [--site] [--no-js]; click|fill|select|expect --role <role> [--name <name>] " +
  "[--value <text>|--option <label>|--text <text>|--absent] [--nth <n>]; expect --text <text> [--absent]; upload --label <name> --file <path>; " +
  "press --key <key>; snapshot|shot --path <file> [--mobile] [--dark]; api <method> <path> [--as <role>] [--body <json>]; http GET|HEAD <path>; " +
  "totp; passkey-register --name <name>; save-session --as <role>";

async function drive(run: Run, stackDir: string, args: string[]): Promise<Record<string, unknown>> {
  const [command, ...rest] = args;
  const { pos, flags } = parse(rest);
  const evidencePath = (p: string) => {
    const full = evidenceFile(run.evidence, p);
    privateDir(dirname(full));
    return full;
  };

  if (command === "api") {
    const [method, path] = pos;
    if (!method || !path) throw new Error("usage: vs drive api GET|POST|PUT|DELETE <path>");
    const cookie = await session(run, stackDir, typeof flags.as === "string" ? flags.as : "admin");
    const res = await fetch(`${run.api_url}${path}`, {
      method,
      headers: { cookie, "content-type": "application/json", "x-cms-csrf": "1" },
      body: typeof flags.body === "string" ? flags.body : undefined,
    });
    const text = await res.text();
    let body: unknown = text;
    try {
      body = text ? JSON.parse(text) : null;
    } catch {}
    const result = { status: res.status, body };
    if (typeof flags.out === "string") writeFileSync(evidencePath(flags.out), JSON.stringify(redactValue(result), null, 2));
    return result;
  }
  if (command === "http") {
    const [method, path] = pos;
    if (!method || !path) throw new Error("usage: vs drive http GET|HEAD <path>");
    // The front door sends no cache-status header. A page served from its cache never reaches Astro, so
    // a new line in the renderer's log for this path means the request missed the cache.
    const renders = () => {
      const log = readFileSync(join(stackDir, "web.log"), "utf8");
      const renderedPath = path.split("?")[0];
      const spellings = renderedPath.endsWith("/") ? [renderedPath] : [renderedPath, `${renderedPath}/`];
      return spellings.reduce((total, spelling) => total + log.split(`] ${spelling} `).length - 1, 0);
    };
    const before = renders();
    const res = await fetch(`${run.site_url}${path}`, { method, redirect: "manual" });
    const html = method === "GET" ? await res.text() : "";
    await new Promise((r) => setTimeout(r, 300));
    const result = {
      status: res.status,
      location: res.headers.get("location"),
      rendered: renders() > before,
      "cache-control": res.headers.get("cache-control"),
      title: html.match(/<title>([^<]*)<\/title>/)?.[1] ?? null,
    };
    if (typeof flags.out === "string") writeFileSync(evidencePath(flags.out), JSON.stringify(redactValue(result), null, 2));
    return result;
  }

  const { chromium } = await import(join(run.tools, "node_modules", "playwright", "index.mjs"));
  const browser = await chromium.connectOverCDP(run.cdp_url);
  const context = browser.contexts()[0];
  const page = context.pages()[0] ?? (await context.newPage());
  page.setDefaultTimeout(Number(flags.timeout ?? 10000));
  const target = () => {
    const name = typeof flags.name === "string" ? flags.name : undefined;
    const loc = page.getByRole(str(flags, "role"), name === undefined ? {} : { name, exact: true });
    return typeof flags.nth === "string" ? loc.nth(Number(flags.nth)) : loc.first();
  };
  const fillTotp = async () => {
    const file = join(stackDir, "totp-secret.txt");
    const shown = page.locator(".auth-key").first();
    let secret = "";
    if ((await shown.count()) > 0) {
      secret = (await shown.innerText()).replaceAll(/\s/g, "");
      writePrivate(file, secret);
    } else if (existsSync(file)) {
      secret = readFileSync(file, "utf8");
    }
    if (!secret) throw new Error("no setup key is visible and none was saved during enrollment");
    // The server refuses a time step it has already accepted for this account, so never fill the same step twice.
    const stepFile = join(stackDir, "totp-last-step.txt");
    const last = existsSync(stepFile) ? Number(readFileSync(stepFile, "utf8")) : -1;
    if (Math.floor(Date.now() / 30_000) <= last) await page.waitForTimeout((last + 1) * 30_000 - Date.now() + 250);
    const at = Date.now();
    await page.getByRole("textbox", { name: /^(Authenticator code|Code)$/ }).fill(totpCode(secret, at));
    writePrivate(stepFile, String(Math.floor(at / 30_000)));
  };
  const result: Record<string, unknown> = {};
  switch (command) {
    case "open": {
      if (typeof flags.as === "string") {
        await context.clearCookies();
        if (flags.as !== "signed-out") {
          const cookie = await session(run, stackDir, flags.as);
          await context.addCookies(
            cookie.split("; ").map((pair) => {
              const i = pair.indexOf("=");
              return { name: pair.slice(0, i), value: pair.slice(i + 1), url: run.admin_url };
            }),
          );
        }
      }
      const path = pos[0] ?? "/";
      const cdp = await context.newCDPSession(page);
      await cdp.send("Emulation.setScriptExecutionDisabled", { value: flags["no-js"] === true });
      await page.goto(`${flags.site ? run.site_url : run.admin_url}${path}`, { waitUntil: "networkidle" });
      result.title = await page.title();
      result.javascript = flags["no-js"] === true ? "off" : "on";
      break;
    }
    case "click":
      await target().click();
      await page.waitForLoadState("networkidle");
      break;
    case "fill":
      await target().fill(str(flags, "value"));
      break;
    case "select": {
      const box = target();
      const option = str(flags, "option");
      if ((await box.evaluate((el: Element) => el.tagName)) === "SELECT") await box.selectOption({ label: option });
      else {
        // The admin's selects are listboxes: open, then pick the option by name.
        await box.click();
        await page.getByRole("option", { name: option, exact: true }).first().click();
      }
      break;
    }
    case "press":
      await page.keyboard.press(str(flags, "key"));
      break;
    case "totp":
      await fillTotp();
      result.ok = true;
      break;
    case "save-session": {
      const role = str(flags, "as");
      const cookie = (await context.cookies(run.admin_url)).find((c) => c.name === "cms_session");
      if (!cookie) throw new Error("the browser has no admin session cookie");
      writePrivate(join(stackDir, `session-${role}.txt`), `cms_session=${cookie.value}`);
      result.role = role;
      break;
    }
    case "passkey-register": {
      const name = str(flags, "name");
      const cdp = await context.newCDPSession(page);
      await cdp.send("WebAuthn.enable");
      await cdp.send("WebAuthn.addVirtualAuthenticator", {
        options: {
          protocol: "ctap2",
          transport: "internal",
          hasResidentKey: true,
          hasUserVerification: true,
          isUserVerified: true,
          automaticPresenceSimulation: true,
        },
      });
      await page.getByRole("button", { name: "Add a passkey", exact: true }).click();
      await page.getByRole("textbox", { name: "Password", exact: true }).fill(password);
      await page.getByRole("button", { name: "Continue", exact: true }).click();
      const box = page.getByRole("textbox", { name: "Name", exact: true });
      const trustedCode = page.getByRole("textbox", { name: "Authenticator code", exact: true });
      const next = await Promise.race([
        box.waitFor({ state: "visible" }).then(() => "name"),
        trustedCode.waitFor({ state: "visible" }).then(() => "code"),
      ]);
      if (next === "code") {
        await fillTotp();
        await page.getByRole("button", { name: "Continue", exact: true }).click();
      }
      await box.waitFor({ state: "visible" });
      await box.fill(name);
      await page.getByRole("button", { name: "Add passkey", exact: true }).click();
      await page.getByText(name, { exact: true }).first().waitFor({ state: "visible" });
      result.name = name;
      break;
    }
    case "upload": {
      const file = resolve(str(flags, "file"));
      const label = str(flags, "label");
      const input = page.getByLabel(label, { exact: true });
      if ((await input.count()) > 0 && (await input.first().getAttribute("type")) === "file") {
        await input.first().setInputFiles(file);
      } else {
        const chooser = page.waitForEvent("filechooser");
        await page.getByRole("button", { name: label, exact: true }).first().click();
        await (await chooser).setFiles(file);
      }
      result.file = file;
      break;
    }
    case "expect": {
      const byText = typeof flags.text === "string" && flags.role === undefined;
      const loc = byText ? page.getByText(String(flags.text)).first() : target();
      if (flags.absent) await loc.waitFor({ state: "hidden" });
      else {
        await loc.waitFor({ state: "visible" });
        if (!byText && typeof flags.text === "string") {
          const text = await loc.innerText();
          if (!text.includes(flags.text)) throw new Error(`text was ${JSON.stringify(text.slice(0, 200))}, wanted ${flags.text}`);
        }
      }
      result.ok = true;
      break;
    }
    case "snapshot": {
      const out = evidencePath(str(flags, "path"));
      // Enrollment and recovery snapshots hold the throwaway account's setup key and codes.
      writePrivate(out, await page.locator("body").ariaSnapshot());
      result.path = out;
      break;
    }
    case "shot": {
      const out = evidencePath(str(flags, "path"));
      const cdp = await context.newCDPSession(page);
      if (flags.mobile) {
        await cdp.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 2, mobile: true });
      }
      if (flags.dark) await cdp.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "dark" }] });
      await page.waitForTimeout(500);
      await page.screenshot({ path: out, fullPage: true });
      await cdp.send("Emulation.clearDeviceMetricsOverride");
      await cdp.send("Emulation.setEmulatedMedia", { features: [] });
      result.path = out;
      break;
    }
    default:
      throw new Error(usage);
  }
  result.url = page.url();
  return result;
}

const [runPath, ...args] = process.argv.slice(2);
const run: Run = JSON.parse(readFileSync(runPath, "utf8"));
// steps.log is evidence others read: secrets in the command or its result are redacted there, not on stdout.
const line: Record<string, unknown> = { at: new Date().toISOString(), command: redactArgs(args) };
try {
  const result = await drive(run, dirname(runPath), args);
  console.log(JSON.stringify(result));
  line.result = redactValue(result);
} catch (e) {
  const error = e instanceof Error ? e.message.split("\n")[0] : String(e);
  console.log(JSON.stringify({ error }));
  line.error = redactValue(error);
  process.exitCode = 1;
} finally {
  privateDir(run.evidence);
  appendFileSync(join(run.evidence, "steps.log"), `${JSON.stringify(line)}\n`);
}
// Exit without closing the browser: the page stays open for the next command.
process.exit();

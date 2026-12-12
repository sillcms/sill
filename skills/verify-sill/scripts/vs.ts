// Seeds the baseline, checks sign-in, writes run.json and the database ownership record, and lists affected
// features for the vs shell script, which is the entry point; run it, not this file. drive.ts holds the browser
// commands.
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

const password = "verify-sill-password";
const roles = ["admin", "editor", "author"] as const;
const featuresDir = join(import.meta.dir, "..", "features");

type Run = {
  root: string;
  database_url: string;
  api_url: string;
  site_url: string;
  admin_url: string;
  cdp_url: string;
  evidence: string;
  tools: string;
};

const readRun = (path: string): Run => JSON.parse(readFileSync(path, "utf8"));

// Admin calls use a signed-in session: a password reset revokes API tokens, and some routes refuse them.
async function session(run: Run, role = "admin"): Promise<string> {
  const res = await fetch(`${run.api_url}/api/v1/admin/session`, {
    method: "POST",
    headers: { "content-type": "application/json", "x-cms-csrf": "1" },
    body: JSON.stringify({ email: `${role}@verify.test`, password }),
  });
  if (!res.ok) throw new Error(`sign-in as ${role}: ${res.status}`);
  // Sign-in also expires a cookie of the same name on an old path; keep only the live one.
  return res.headers
    .getSetCookie()
    .filter((c) => !/max-age=0|expires=thu, 01 jan 1970/i.test(c) && !/^[^=]+=;/.test(c))
    .map((c) => c.split(";")[0])
    .join("; ");
}

async function adminFetch(run: Run, cookie: string, method: string, path: string, body?: string) {
  return fetch(`${run.api_url}${path}`, {
    method,
    headers: { cookie, "content-type": "application/json", "x-cms-csrf": "1" },
    body,
  });
}

function sill(runPath: string, ...args: string[]): string {
  const run = readRun(runPath);
  const out = Bun.spawnSync([join(dirname(runPath), "sill"), ...args], {
    cwd: dirname(runPath),
    env: { ...process.env, DATABASE_URL: run.database_url, ADMIN_URL: run.admin_url },
  });
  if (out.exitCode !== 0) throw new Error(`sill ${args.join(" ")}: ${out.stderr.toString()}`);
  return out.stdout.toString();
}

async function setPassword(runPath: string, email: string) {
  const run = readRun(runPath);
  const link = sill(runPath, "user", "reset-link", email).match(/token=(\S+)/);
  if (!link) throw new Error(`no reset link for ${email}`);
  const res = await fetch(`${run.api_url}/api/v1/admin/password-reset`, {
    method: "POST",
    headers: { "content-type": "application/json", "x-cms-csrf": "1" },
    body: JSON.stringify({ token: link[1], password }),
  });
  if (res.status !== 204) throw new Error(`password reset for ${email}: ${res.status} ${await res.text()}`);
}

// The baseline every feature file assumes; features/README.md lists it for readers.
async function seed(runPath: string) {
  const run = readRun(runPath);
  sill(runPath, "user", "create", "--email", "admin@verify.test", "--name", "Verify admin", "--role", "administrator");
  sill(runPath, "user", "create", "--email", "editor@verify.test", "--name", "Verify editor", "--role", "editor");
  sill(runPath, "user", "create", "--email", "author@verify.test", "--name", "Verify author", "--role", "author");
  for (const role of roles) await setPassword(runPath, `${role}@verify.test`);
  const cookie = await session(run);
  const call = async <T>(method: string, path: string, body?: unknown): Promise<T> => {
    const res = await adminFetch(run, cookie, method, `/api/v1/admin${path}`, body === undefined ? undefined : JSON.stringify(body));
    if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${await res.text()}`);
    if (res.status === 204) return undefined as T;
    return ((await res.json()) as { data: T }).data;
  };
  await call("POST", "/languages", { code: "ar", name: "العربية", url_prefix: "ar" });

  const para = (text: string) => ({
    _type: "block",
    _key: crypto.randomUUID().slice(0, 8),
    style: "normal",
    markDefs: [],
    children: [{ _type: "span", _key: "s1", text, marks: [] }],
  });
  type Created = { id: string };
  const entry = (type: string, slug: string, title: string) =>
    call<Created>("POST", "/entries", { type, lang: "en", slug, title, body: [para(`${title} body.`)], seo: {} });
  const post = await entry("post", "seed-post-one", "Seed post one");
  await call("POST", `/entries/${post.id}/status`, { status: "published" });
  await entry("post", "seed-draft", "Seed draft");
  const home = await entry("page", "home", "Home");
  await call("POST", `/entries/${home.id}/status`, { status: "published" });
  const about = await entry("page", "about", "About");
  await call("POST", `/entries/${about.id}/status`, { status: "published" });
  const news = await call<Created>("POST", "/terms", { taxonomy: "category", lang: "en", slug: "news", name: "News" });
  await call("POST", "/terms", { taxonomy: "tag", lang: "en", slug: "release", name: "Release" });
  await call("PUT", `/entries/${post.id}/terms`, { term_ids: [news.id] });
  await call("PUT", "/menus/main/en", {
    name: "Main",
    items: [{ position: 0, label: "About", entry_id: about.id, children: [] }],
  });
  await call("POST", "/redirects", { source_path: "/old-about", target: "/about/", status: 301 });
  console.log("seeded");
}

// Builds run.json from the shell's name/value pairs; names starting "pid." go under pids as numbers,
// and names starting "started." go under started as each process's start time from ps.
export function buildRun(pairs: string[]): Record<string, unknown> {
  if (pairs.length % 2 !== 0) throw new Error("write-run takes name value pairs");
  const run: Record<string, unknown> = {};
  const pids: Record<string, number> = {};
  const started: Record<string, string> = {};
  for (let i = 0; i < pairs.length; i += 2) {
    const [name, value] = [pairs[i], pairs[i + 1]];
    if (name.startsWith("pid.")) {
      if (!/^[0-9]+$/.test(value)) throw new Error(`${name} is not a PID: ${value}`);
      pids[name.slice(4)] = Number(value);
    } else if (name.startsWith("started.")) {
      if (!value) throw new Error(`${name} is empty`);
      started[name.slice(8)] = value;
    } else run[name] = value;
  }
  run.pids = pids;
  run.started = started;
  return run;
}

export type Owner = { database: string; root: string };

// Only names vs itself makes: cms_dev_ and the 16 hex digits of the checkout path's hash.
export const ownedName = /^cms_dev_[0-9a-f]{16}$/;

// True only when the record vs wrote before creating the database names this database and this checkout.
export function ownsDatabase(record: unknown, database: string, root: string): boolean {
  if (!ownedName.test(database)) return false;
  if (!record || typeof record !== "object") return false;
  const r = record as Partial<Owner>;
  return r.database === database && r.root === root;
}

function readJSON(path: string): unknown {
  try {
    return JSON.parse(readFileSync(path, "utf8"));
  } catch {
    return undefined;
  }
}

export type Feature = { id: string; sources: string[]; file: string; body: string };

export function loadFeatures(dir = featuresDir): Feature[] {
  return readdirSync(dir)
    .filter((f) => f.endsWith(".md") && f !== "README.md")
    .map((f) => {
      const body = readFileSync(join(dir, f), "utf8");
      const front = body.match(/^---\n([\s\S]*?)\n---\n/)?.[1] ?? "";
      const id = front.match(/^id: (.+)$/m)?.[1]?.trim() ?? "";
      const sources = (front.match(/^sources: \[(.*)\]$/m)?.[1] ?? "")
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      return { id, sources, file: f, body };
    });
}

export function affected(paths: string[], features = loadFeatures()): string[] {
  return features
    .filter((f) => paths.some((p) => f.sources.some((g) => new Bun.Glob(g).match(p))))
    .map((f) => f.id);
}

if (import.meta.main) {
  const [action, ...args] = process.argv.slice(2);
  try {
    if (action === "seed") await seed(args[0]);
    else if (action === "write-run") writeFileSync(args[0], `${JSON.stringify(buildRun(args.slice(1)), null, 2)}\n`, { mode: 0o600 });
    else if (action === "owner-write") {
      const [file, database, root] = args;
      if (!ownedName.test(database)) throw new Error(`refusing to own ${database}: not a vs database name`);
      writeFileSync(file, `${JSON.stringify({ database, root } satisfies Owner)}\n`, { mode: 0o600 });
    } else if (action === "owner-check") {
      const [file, database, root] = args;
      if (!ownsDatabase(readJSON(file), database, root)) throw new Error(`${file} does not record ${database} for ${root}`);
    }
    else if (action === "signin-check") await session(readRun(args[0]));
    else if (action === "affected") {
      const [root, base, head = "HEAD"] = args;
      const diff = Bun.spawnSync(["git", "-C", root, "diff", "--name-only", `${base}...${head}`]);
      if (diff.exitCode !== 0) throw new Error(diff.stderr.toString());
      const ids = affected(diff.stdout.toString().split("\n").filter(Boolean));
      console.log(ids.join("\n") || "(no mapped feature)");
    } else throw new Error(`unknown action ${action}`);
  } catch (e) {
    console.error(`vs: ${e instanceof Error ? e.message : String(e)}`);
    process.exit(1);
  }
}

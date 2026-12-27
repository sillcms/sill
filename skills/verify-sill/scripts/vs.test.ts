import { describe, expect, test } from "bun:test";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { affected, buildRun, loadFeatures, ownsDatabase } from "./vs.ts";

const root = join(import.meta.dir, "..", "..", "..");
const features = loadFeatures();
const headings = ["Sub-features", "How to get to it (user POV)", "Driving it with verify-sill", "Gotchas"];

function files(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const full = join(dir, name);
    return statSync(full).isDirectory() ? files(full) : [relative(root, full)];
  });
}

describe("feature files", () => {
  test("cover the areas the map starts with", () => {
    expect(features.map((f) => f.id).sort()).toEqual(["account-security", "audit-log", "cache-settings", "comments", "email", "entries", "home", "media", "menus", "publishing", "redirects", "terms", "theme", "users"]);
  });

  for (const f of features) {
    test(`${f.file} follows the contract`, () => {
      expect(f.file).toBe(`${f.id}.md`);
      expect(f.sources.length).toBeGreaterThan(0);
      expect(f.body).toMatch(/^last-verified: .+$/m);
      expect(f.body).toMatch(/\n# .+\n\n[^#\n].+\n/);
      expect([...f.body.matchAll(/^## (.+)$/gm)].map((m) => m[1])).toEqual(headings);
      expect(f.body).toContain("Preconditions:");
    });

    test(`${f.file} sources each match a file`, () => {
      const all = files(join(root, "admin", "src")).concat(files(join(root, "api")), files(join(root, "web", "src")));
      for (const glob of f.sources) {
        expect(all.some((p) => new Bun.Glob(glob).match(p)), glob).toBe(true);
      }
    });
  }

  test("every admin route file is mapped or listed as not mapped yet", () => {
    const readme = readFileSync(join(import.meta.dir, "..", "features", "README.md"), "utf8");
    const unmapped = [...readme.split("## Not mapped yet")[1].matchAll(/`([^`]+)`/g)].map((m) => m[1]);
    const routes = files(join(root, "admin", "src", "routes", "_app"));
    const missing = routes.filter(
      (p) => affected([p], features).length === 0 && !unmapped.some((g) => new Bun.Glob(g).match(p)),
    );
    expect(missing).toEqual([]);
  });
});

describe("affected", () => {
  test("maps changed files to features", () => {
    expect(affected(["admin/src/routes/_app/media.tsx", "api/internal/redirects/redirects.go"], features).sort()).toEqual([
      "media",
      "redirects",
    ]);
    expect(affected(["README.md"], features)).toEqual([]);
  });
});

// vs-shell.test.ts writes run.json through vs up with a quote and a backslash in the path.
describe("run.json", () => {
  test("refuses a PID that is not a number", () => {
    expect(() => buildRun(["pid.api", ""])).toThrow();
    expect(() => buildRun(["root"])).toThrow();
  });

  test("refuses an empty start time", () => {
    expect(() => buildRun(["started.api", ""])).toThrow();
    expect(buildRun(["started.api", "Sat Dec 12 09:52:57 2026"]).started).toEqual({ api: "Sat Dec 12 09:52:57 2026" });
  });
});

describe("ownsDatabase", () => {
  const db = "cms_dev_0123456789abcdef";
  const root = "/work/sill";
  test("needs a record naming this database and this checkout", () => {
    expect(ownsDatabase({ database: db, root }, db, root)).toBe(true);
    expect(ownsDatabase(undefined, db, root)).toBe(false);
    expect(ownsDatabase({ database: db, root: "/work/other" }, db, root)).toBe(false);
    expect(ownsDatabase({ database: "cms_dev_fedcba9876543210", root }, db, root)).toBe(false);
  });
  test("never owns cms or a name outside cms_dev_", () => {
    for (const name of ["cms", "cms_test_0123456789abcdef", "cms_dev_123", "cms_dev_0123456789abcdef; DROP DATABASE cms"]) {
      expect(ownsDatabase({ database: name, root }, name, root)).toBe(false);
    }
  });
});

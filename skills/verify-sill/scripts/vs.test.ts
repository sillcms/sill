import { describe, expect, test } from "bun:test";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { affected, loadFeatures } from "./vs.ts";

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
  test("cover the seven areas the map starts with", () => {
    expect(features.map((f) => f.id).sort()).toEqual(["cache", "entries", "media", "menus", "redirects", "terms", "users"]);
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
      const all = files(join(root, "admin", "src")).concat(files(join(root, "api")));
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

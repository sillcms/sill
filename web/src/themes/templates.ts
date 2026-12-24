import { isBuiltinTaxonomy } from "../lib/paths";

export type TemplateContext =
  | { kind: "single"; type: string; slug: string }
  | { kind: "page"; slug: string }
  | { kind: "archive"; type: string }
  | { kind: "taxonomy"; taxonomy: string; slug: string }
  | { kind: "search" }
  | { kind: "not-found" };

export function templateCandidates(context: TemplateContext): string[] {
  switch (context.kind) {
    case "single":
      return [`single-${context.type}-${context.slug}`, `single-${context.type}`, "single", "singular", "index"];
    case "page":
      return [`page-${context.slug}`, "page", "singular", "index"];
    case "archive":
      return [`archive-${context.type}`, "archive", "index"];
    case "taxonomy":
      // The prefix keeps a declared key such as "search" from naming another template.
      return isBuiltinTaxonomy(context.taxonomy)
        ? [`${context.taxonomy}-${context.slug}`, context.taxonomy, "archive", "index"]
        : [`taxonomy-${context.taxonomy}-${context.slug}`, `taxonomy-${context.taxonomy}`, "archive", "index"];
    case "search":
      return ["search", "index"];
    case "not-found":
      return ["404", "index"];
  }
}

// Pages keep their historical page-* template names; every other declared
// type uses the single-<type> family.
export function entryTemplateContext(entry: { type: string; slug: string }): TemplateContext {
  return entry.type === "page" ? { kind: "page", slug: entry.slug } : { kind: "single", type: entry.type, slug: entry.slug };
}

export function resolveTemplate(available: ReadonlySet<string>, context: TemplateContext): string | undefined {
  return templateCandidates(context).find((candidate) => available.has(candidate));
}

// Shared reading and display of an entry's declared custom fields. Kept free
// of Astro APIs so Bun tests can exercise it directly.
import type { ContentField, ContentType, Entry } from "./cms";

export type DisplayField = { key: string; label: string; text: string };

type KindValueMap = {
  text: string;
  textarea: string;
  number: number;
  boolean: boolean;
  date: string;
  datetime: string;
  select: string;
  multiselect: string[];
  url: string;
  email: string;
  media: string;
  reference: string | string[];
};
export type FieldKindValue<K extends ContentField["kind"]> = KindValueMap[K];

function stringList(value: unknown): string[] | undefined {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : undefined;
}

function declaredField(typeDef: ContentType | undefined, key: string, kind: ContentField["kind"]): ContentField | undefined {
  const field = typeDef?.fields.find((candidate) => candidate.key === key && candidate.kind === kind);
  return field && !field.admin_only ? field : undefined;
}

// Typed accessor for a theme: the kind argument is checked against the
// manifest entry and decides the returned value's TypeScript type.
export function fieldValue(entry: Pick<Entry, "fields">, typeDef: ContentType | undefined, key: string, kind: "number"): number | undefined;
export function fieldValue(entry: Pick<Entry, "fields">, typeDef: ContentType | undefined, key: string, kind: "boolean"): boolean | undefined;
export function fieldValue(entry: Pick<Entry, "fields">, typeDef: ContentType | undefined, key: string, kind: "multiselect"): string[] | undefined;
export function fieldValue(entry: Pick<Entry, "fields">, typeDef: ContentType | undefined, key: string, kind: "reference"): string | string[] | undefined;
export function fieldValue(
  entry: Pick<Entry, "fields">,
  typeDef: ContentType | undefined,
  key: string,
  kind: "text" | "textarea" | "date" | "datetime" | "select" | "url" | "email" | "media",
): string | undefined;
export function fieldValue(entry: Pick<Entry, "fields">, typeDef: ContentType | undefined, key: string, kind: ContentField["kind"]): unknown {
  const field = declaredField(typeDef, key, kind);
  const value = field ? entry.fields?.[key] : undefined;
  if (!field) return undefined;
  if (kind === "number") return typeof value === "number" ? value : undefined;
  if (kind === "boolean") return typeof value === "boolean" ? value : undefined;
  if (kind === "multiselect") return stringList(value);
  if (kind === "reference" && field.multiple) return stringList(value);
  return typeof value === "string" ? value : undefined;
}

function scalarText(value: string | number | boolean, field: ContentField, lang: string): string {
  if (field.kind === "boolean") return value === true ? "Yes" : "No";
  if (field.kind === "date" && typeof value === "string") return new Intl.DateTimeFormat(lang, { dateStyle: "long" }).format(new Date(`${value}T00:00:00Z`));
  if (field.kind === "datetime" && typeof value === "string") return new Intl.DateTimeFormat(lang, { dateStyle: "long", timeStyle: "short" }).format(new Date(value));
  return String(value);
}

export function displayValue(value: unknown, field: ContentField, lang: string): string {
  if (Array.isArray(value)) {
    return value
      .filter((item): item is string | number | boolean => ["string", "number", "boolean"].includes(typeof item))
      .map((item) => scalarText(item, field, lang))
      .join(", ")
      .replace(/\s+/g, " ")
      .trim();
  }
  if (typeof value === "string" || typeof value === "number" || typeof value === "boolean") return scalarText(value, field, lang).replace(/\s+/g, " ").trim();
  return "";
}

// The fields the default rendering lists, in declaration order. Admin-only
// fields are excluded here as well as by the public API, so a theme that uses
// this helper cannot accidentally print one.
export function displayFields(entry: Pick<Entry, "fields">, typeDef: ContentType | undefined, lang: string): DisplayField[] {
  return (typeDef?.fields ?? [])
    .filter((field) => !field.admin_only)
    .map((field) => ({ key: field.key, label: field.label, text: displayValue(entry.fields?.[field.key], field, lang) }))
    .filter((field) => field.text !== "");
}

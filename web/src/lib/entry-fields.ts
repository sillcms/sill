// Shared reading and display of an entry's declared custom fields. Kept free
// of Astro APIs so Bun tests can exercise it directly.
import type { ContentField, ContentType, Entry } from "./cms";

export type FieldSource = Pick<Entry, "fields">;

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

// Reads one value, typed by the kind argument, which must match the manifest.
// Themes use declaredFields (declared-fields.ts), generated on top of this.
export function fieldValue(entry: FieldSource, typeDef: ContentType | undefined, key: string, kind: "number"): number | undefined;
export function fieldValue(entry: FieldSource, typeDef: ContentType | undefined, key: string, kind: "boolean"): boolean | undefined;
export function fieldValue(entry: FieldSource, typeDef: ContentType | undefined, key: string, kind: "multiselect"): string[] | undefined;
export function fieldValue(entry: FieldSource, typeDef: ContentType | undefined, key: string, kind: "reference"): string | string[] | undefined;
export function fieldValue(
  entry: FieldSource,
  typeDef: ContentType | undefined,
  key: string,
  kind: "text" | "textarea" | "date" | "datetime" | "select" | "url" | "email" | "media",
): string | undefined;
export function fieldValue(entry: FieldSource, typeDef: ContentType | undefined, key: string, kind: ContentField["kind"]): unknown {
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
  if (field.kind === "date") return dateText(value, `${value}T00:00:00Z`, new Intl.DateTimeFormat(lang, { dateStyle: "long", timeZone: "UTC" }));
  if (field.kind === "datetime") return dateText(value, String(value), new Intl.DateTimeFormat(lang, dateTimeStyle));
  return field.options?.find((option) => option.value === value)?.label ?? String(value);
}

// Every visitor gets the same cached page, so a time is shown in UTC and says so.
const dateTimeStyle = { year: "numeric", month: "long", day: "numeric", hour: "numeric", minute: "2-digit", timeZone: "UTC", timeZoneName: "short" } as const;

// A value stored before the field was a date may not be one.
function dateText(value: string | number | boolean, iso: string, format: Intl.DateTimeFormat): string {
  const date = new Date(iso);
  return Number.isNaN(date.getTime()) ? String(value) : format.format(date);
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
// this helper cannot accidentally print one. A media or reference value is an
// id, which tells a visitor nothing.
export function displayFields(entry: FieldSource, typeDef: ContentType | undefined, lang: string): DisplayField[] {
  return (typeDef?.fields ?? [])
    .filter((field) => !field.admin_only && field.kind !== "media" && field.kind !== "reference")
    .map((field) => ({ key: field.key, label: field.label, text: displayValue(entry.fields?.[field.key], field, lang) }))
    .filter((field) => field.text !== "");
}

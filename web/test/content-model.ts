import type { ContentField, ContentModel } from "../src/lib/cms";

export function modelWithEvent(fields: ContentField[] = []): ContentModel {
  return {
    model_hash: "test-event-model",
    types: [
      {
        key: "post",
        label: "Posts",
        singular: "post",
        plural: "posts",
        icon: "newspaper",
        drafts: true,
        revisions: true,
        preview: true,
        search: true,
        seo: true,
        url_pattern: "/blog/{slug}",
        list_columns: ["title"],
        fields: [],
      },
      {
        key: "page",
        label: "Pages",
        singular: "page",
        plural: "pages",
        icon: "file-text",
        drafts: true,
        revisions: true,
        preview: true,
        search: true,
        seo: true,
        url_pattern: "/{slug}",
        list_columns: ["title"],
        fields: [],
      },
      {
        key: "event",
        label: "Events",
        singular: "event",
        plural: "events",
        icon: "calendar",
        drafts: true,
        revisions: true,
        preview: true,
        search: true,
        seo: true,
        url_pattern: "/events/{slug}",
        list_columns: ["title"],
        fields,
      },
    ],
  };
}

export function textField(key: string, label = key): ContentField {
  return { key, kind: "text", label, required: false, translatable: true, searchable: false, unique: false, admin_only: false, sortable: false };
}

// modelWithEvent plus talks, which have entries but no pages.
export function modelWithTalk(fields: ContentField[] = []): ContentModel {
  const base = modelWithEvent(fields);
  const talks = base.types
    .filter((type) => type.key === "event")
    .map((type) => ({ ...type, key: "talk", label: "Talks", singular: "talk", plural: "talks", url_pattern: "", fields: [] }));
  return { ...base, types: [...base.types, ...talks] };
}

// A type declared without URLPattern has entries in the API but no pages of its own.
export function pagelessTypeModel(): ContentModel {
  const base = modelWithEvent();
  return { ...base, types: base.types.map((type) => (type.key === "event" ? { ...type, url_pattern: "" } : type)) };
}

// modelWithEvent plus topics on posts and events, and series, which have no archives.
export function modelWithTopic(): ContentModel {
  return {
    ...modelWithEvent(),
    taxonomies: [
      { key: "topic", label: "Topics", singular: "topic", plural: "topics", nested: true, types: ["post", "event"], url_pattern: "/topics/{slug}" },
      { key: "series", label: "Series", singular: "series", plural: "series", nested: false, types: ["post"], url_pattern: "" },
    ],
  };
}

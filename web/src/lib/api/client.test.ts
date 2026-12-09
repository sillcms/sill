import { describe, expect, test } from "bun:test";
import { type AdminPaths, ApiError, createClient, type PublicPaths } from "./client";
import { mustAt } from "../../test-utils";

function recorder(status: number, payload?: unknown) {
  const calls: { url: string; init: RequestInit }[] = [];
  const fetch = (async (url: URL, init: RequestInit) => {
    calls.push({ url: url.toString(), init });
    return new Response(payload === undefined ? null : JSON.stringify(payload), { status });
  }) as unknown as typeof globalThis.fetch;
  return { calls, fetch };
}

describe("createClient", () => {
  test("fills path parameters, query and bearer token", async () => {
    const { calls, fetch } = recorder(200, { data: [] });
    const api = createClient<AdminPaths>({ baseUrl: "http://cms.test/", token: "cms_abc", fetch });
    const out = await api("get", "/api/v1/admin/entries/{id}/revisions", { path: { id: "a b" } });
    expect(out.data).toEqual([]);
    expect(mustAt(calls, 0).url).toBe("http://cms.test/api/v1/admin/entries/a%20b/revisions");
    expect((mustAt(calls, 0).init.headers as Record<string, string>).Authorization).toBe("Bearer cms_abc");

    await api("get", "/api/v1/admin/terms", { query: { taxonomy: "tag", limit: 10, offset: undefined } });
    expect(mustAt(calls, 1).url).toBe("http://cms.test/api/v1/admin/terms?taxonomy=tag&limit=10");

    const site = createClient<PublicPaths>({ baseUrl: "http://cms.test", fetch });
    // @ts-expect-error lang is a required query parameter
    await site("get", "/entries", { query: { lang: undefined } });
  });

  test("sends a JSON body", async () => {
    const { calls, fetch } = recorder(200, { data: { role: "editor" } });
    const api = createClient<AdminPaths>({ baseUrl: "http://cms.test", fetch });
    const out = await api("put", "/api/v1/admin/users/{id}/role", { path: { id: "u1" }, body: { role: "editor" } });
    expect(out.data.role).toBe("editor");
    expect(mustAt(calls, 0).init.method).toBe("PUT");
    expect(mustAt(calls, 0).init.body).toBe('{"role":"editor"}');
    // @ts-expect-error role must be one of the declared roles
    await api("put", "/api/v1/admin/users/{id}/role", { path: { id: "u1" }, body: { role: "owner" } });
    // @ts-expect-error the route has no POST operation
    await api("post", "/api/v1/admin/users/{id}/role").catch(() => undefined);
  });

  test("returns nothing for 204", async () => {
    const { fetch } = recorder(204);
    const api = createClient<AdminPaths>({ baseUrl: "http://cms.test", fetch });
    expect(await api("delete", "/api/v1/admin/users/{id}", { path: { id: "u1" } })).toBeUndefined();
  });

  test("throws ApiError with the problem details", async () => {
    const problem = { status: 422, detail: "lang is required", code: "validation" };
    const { fetch } = recorder(422, problem);
    const api = createClient<PublicPaths>({ baseUrl: "http://cms.test/api/public/v1", fetch });
    const err = await api("get", "/entries", { query: { lang: "" } }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(422);
    expect((err as ApiError).message).toBe("lang is required");
    expect((err as ApiError).problem?.code).toBe("validation");
  });
});

// Typed fetch wrapper over the generated OpenAPI types in *-schema.ts.
import type { components } from "./admin-schema";

export type { paths as AdminPaths } from "./admin-schema";
export type { paths as PublicPaths } from "./public-schema";
export type Problem = components["schemas"]["Problem"];

type Method = "get" | "put" | "post" | "delete" | "patch";
type MethodsOf<Item> = { [M in Method]-?: [NonNullable<Item[M & keyof Item]>] extends [never] ? never : M }[Method];
type Operation<Paths, P extends keyof Paths, M extends Method> = NonNullable<Paths[P][M & keyof Paths[P]]>;
type Params<Op, In extends string> = Op extends { parameters: { [K in In]?: infer V } } ? Exclude<V, undefined> : never;
type JsonBody<Op> = Op extends { requestBody?: { content: { "application/json": infer B } } } ? B : never;
type JsonOf<R> = R extends { content: { "application/json": infer T } } ? T : undefined;
type Success<Op> = Op extends { responses: infer R }
  ? { [S in keyof R]: S extends 200 | 201 | 202 | 204 ? JsonOf<R[S]> : never }[keyof R]
  : never;

export type RequestOptions<Op> = {
  path?: Params<Op, "path">;
  query?: Params<Op, "query">;
  body?: JsonBody<Op>;
  signal?: AbortSignal;
};

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly problem?: Problem,
  ) {
    super(problem?.detail ?? `HTTP ${status}`);
  }
}

export type ClientOptions = { baseUrl: string; token?: string; fetch?: typeof fetch };

export function createClient<Paths extends object>(opts: ClientOptions) {
  const doFetch = opts.fetch ?? fetch;
  return async function request<P extends keyof Paths & string, M extends MethodsOf<Paths[P]>>(
    method: M,
    path: P,
    options: RequestOptions<Operation<Paths, P, M>> = {},
  ): Promise<Success<Operation<Paths, P, M>>> {
    const pathParams = (options.path ?? {}) as Record<string, string>;
    const url = new URL(
      opts.baseUrl.replace(/\/$/, "") + path.replace(/\{(\w+)\}/g, (_, name: string) => encodeURIComponent(pathParams[name])),
    );
    for (const [key, value] of Object.entries((options.query ?? {}) as Record<string, unknown>)) {
      if (value !== undefined) url.searchParams.set(key, String(value));
    }
    const headers: Record<string, string> = { Accept: "application/json" };
    if (opts.token) headers.Authorization = `Bearer ${opts.token}`;
    let body: string | undefined;
    if (options.body !== undefined) {
      headers["Content-Type"] = "application/json";
      body = JSON.stringify(options.body);
    }
    const res = await doFetch(url, { method: method.toUpperCase(), headers, body, signal: options.signal });
    if (!res.ok) {
      const problem = (await res.json().catch(() => undefined)) as Problem | undefined;
      throw new ApiError(res.status, problem);
    }
    if (res.status === 204 || res.status === 202) return undefined as Success<Operation<Paths, P, M>>;
    return (await res.json()) as Success<Operation<Paths, P, M>>;
  };
}

import { writeFileSync } from "node:fs";
import type { AstroIntegration, AstroPrerenderer } from "astro";

type Rendered = Awaited<ReturnType<AstroPrerenderer["render"]>>;

/**
 * Keeps a JSON file at reportPath that names the page the build is rendering,
 * as `{"page":"/blog/hello/"}`, and an empty page between and after renders.
 * The CMS reads it when a build fails. It is written from outside the page's
 * code, so nothing a page prints can change it.
 */
export function buildReport(reportPath: string): AstroIntegration {
  return {
    name: "cms-build-report",
    hooks: {
      "astro:build:start": ({ setPrerenderer }) => {
        const report = pageReport(reportPath);
        setPrerenderer((prerenderer) => ({
          ...prerenderer,
          render: (request, options) => report(request.url, () => prerenderer.render(request, options)),
        }));
      },
    },
  };
}

/** Returns a function that runs one page's render while reportPath names that page. */
export function pageReport(reportPath: string): (url: string, render: () => Promise<Rendered>) => Promise<Rendered> {
  const rendering = new Set<string>();
  let failed: string | undefined;
  const write = () => {
    const [oldest = ""] = rendering;
    writeFileSync(reportPath, JSON.stringify({ page: failed ?? oldest }));
  };
  return async (url, render) => {
    const page = pagePath(url);
    rendering.add(page);
    write();
    try {
      const result = await render();
      // A page streams its body, so it can still fail after render returns.
      if (result instanceof Response) return await buffered(result);
      return { ...result, response: await buffered(result.response) };
    } catch (error) {
      failed ??= page;
      throw error;
    } finally {
      rendering.delete(page);
      write();
    }
  };
}

async function buffered(response: Response): Promise<Response> {
  if (!response.body) return response;
  return new Response(await response.arrayBuffer(), response);
}

function pagePath(url: string): string {
  const { pathname } = new URL(url);
  try {
    return decodeURI(pathname);
  } catch {
    return pathname;
  }
}

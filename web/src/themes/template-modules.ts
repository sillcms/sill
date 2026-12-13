import { resolveTemplate, type TemplateContext } from "./templates";

type TemplateComponent = (props: any) => any;

const modules = import.meta.glob<TemplateComponent>("./*/*.astro", { eager: true, import: "default" });

function templateName(path: string, themeKey: string): string | undefined {
  const prefix = `./${themeKey}/`;
  if (!path.startsWith(prefix) || !path.endsWith(".astro")) return undefined;
  return path.slice(prefix.length, -".astro".length);
}

export function themeTemplateNames(themeKey: string): Set<string> {
  return new Set(Object.keys(modules).map((path) => templateName(path, themeKey)).filter((name): name is string => Boolean(name)));
}

export function themeTemplate(themeKey: string, context: TemplateContext): { name: string; component: TemplateComponent } | undefined {
  const name = resolveTemplate(themeTemplateNames(themeKey), context);
  if (!name) return undefined;
  const component = modules[`./${themeKey}/${name}.astro`];
  if (!component) return undefined;
  return { name, component };
}

declare module "css-tree" {
  export interface CssNode {
    type: string;
    prelude?: unknown;
    block?: unknown;
    property?: string;
    value?: unknown;
    important?: boolean | string;
  }
  export function generate(node: unknown): string;
  export function parse(css: string): unknown;
  export function walk(node: unknown, callback: (node: CssNode) => void): void;
}

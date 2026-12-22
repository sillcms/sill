import { generate, parse as parseCss, walk } from "css-tree";
import { parse as parseSelector, stringify as stringifySelector, SelectorType, type Selector } from "css-what";
import { is as matchesSelector } from "css-select";
import { Element } from "domhandler";
import { appendChild } from "domutils";
import { Features, transform } from "lightningcss";

type Specificity = [number, number, number];
type Winner = { value: string; important: boolean; specificity: Specificity; order: number };

export function testElement(tag: string, attributes: Record<string, string> = {}, parent?: Element): Element {
  const node = new Element(tag, attributes);
  if (parent) appendChild(parent, node);
  return node;
}

function zero(): Specificity {
  return [0, 0, 0];
}

function add(left: Specificity, right: Specificity): Specificity {
  return [left[0] + right[0], left[1] + right[1], left[2] + right[2]];
}

function compare(left: Specificity, right: Specificity): number {
  for (let index = 0; index < 3; index++) {
    const difference = (left[index] ?? 0) - (right[index] ?? 0);
    if (difference) return difference;
  }
  return 0;
}

function selectorListSpecificity(selectors: Selector[][]): Specificity {
  return selectors.reduce((best, selector) => {
    const specificity = selector.reduce((sum, part) => add(sum, partSpecificity(part)), zero());
    return compare(specificity, best) > 0 ? specificity : best;
  }, zero());
}

function partSpecificity(part: Selector): Specificity {
  if (part.type === SelectorType.Attribute) return part.name === "id" && part.action === "equals" ? [1, 0, 0] : [0, 1, 0];
  if (part.type === SelectorType.Tag || part.type === SelectorType.PseudoElement) return [0, 0, 1];
  if (part.type !== SelectorType.Pseudo) return zero();
  if (part.name === "where") return zero();
  if ((part.name === "is" || part.name === "not") && Array.isArray(part.data)) return selectorListSpecificity(part.data);
  return [0, 1, 0];
}

function compareWinners(candidate: Winner, current: Winner | undefined): boolean {
  if (!current) return true;
  if (candidate.important !== current.important) return candidate.important;
  const specificity = compare(candidate.specificity, current.specificity);
  return specificity > 0 || specificity === 0 && candidate.order >= current.order;
}

function flattenNesting(css: string): string {
  return transform({ filename: "cascade-test.css", code: new TextEncoder().encode(css), include: Features.Nesting }).code.toString();
}

// Computes the ordinary author-origin cascade for a small test DOM. Conditional
// at-rules count as matching: this checks which declaration wins when it applies.
export function cascadedValues(css: string, target: Element, properties: string[]): Record<string, string | undefined> {
  const wanted = new Set(properties);
  const winners = new Map<string, Winner>();
  let order = 0;
  walk(parseCss(flattenNesting(css)), (node) => {
    if (node.type !== "Rule") return;
    const found: { property: string; value: string; important: boolean }[] = [];
    walk(node.block, (child) => {
      const property = child.property;
      if (child.type !== "Declaration" || typeof property !== "string" || !wanted.has(property)) return;
      found.push({ property, value: generate(child.value).trim(), important: child.important === true });
    });
    if (!found.length) return;
    const selectorText = generate(node.prelude);
    let matched: Specificity | null = null;
    for (const selector of parseSelector(selectorText)) {
      if (!matchesSelector(target, stringifySelector([selector]))) continue;
      const specificity = selector.reduce((sum, part) => add(sum, partSpecificity(part)), zero());
      if (!matched || compare(specificity, matched) > 0) matched = specificity;
    }
    if (!matched) return;
    for (const declaration of found) {
      const candidate = { ...declaration, specificity: matched, order: order++ };
      if (compareWinners(candidate, winners.get(declaration.property))) winners.set(declaration.property, candidate);
    }
  });
  return Object.fromEntries(properties.map((property) => [property, winners.get(property)?.value]));
}

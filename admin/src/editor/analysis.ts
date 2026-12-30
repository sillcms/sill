import type { PTObject } from '../pt/convert';
import { canonicalSlug, slugify, slugifyKept } from '../slug';
import { bodyHeadings, type Heading, headingLevel } from './headings';

export type CheckStatus = 'good' | 'warn' | 'bad';
export type Check = { id: string; status: CheckStatus; message: string };
export type Metrics = { words: number; characters: number; readingMinutes: number };
export type AnalysisInput = {
  title: string;
  slug: string;
  seoTitle: string;
  description: string;
  body: readonly PTObject[];
  keyword: string;
};

export const WORDS_PER_MINUTE = 200;
export const TITLE_RANGE = { min: 30, max: 60 } as const;
export const DESCRIPTION_RANGE = { min: 50, max: 160 } as const;
const MIN_BODY_WORDS = 300;
const LONG_SENTENCE_WORDS = 20;
const LONG_SENTENCE_SHARE = 0.25;
const LONG_PARAGRAPH_WORDS = 150;
const DENSITY = { min: 0.5, max: 2.5 } as const;

type TextBlock = { style: string; listItem: boolean; text: string; links: string[] };

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

function textBlocks(body: readonly PTObject[]): TextBlock[] {
  const out: TextBlock[] = [];
  for (const b of body) {
    if (b._type !== 'block') continue;
    const children = Array.isArray(b.children) ? b.children.filter(isRecord) : [];
    const defs = Array.isArray(b.markDefs) ? b.markDefs.filter(isRecord) : [];
    const used = new Set(children.flatMap((c) => (Array.isArray(c.marks) ? c.marks : [])));
    const links = defs.flatMap((d) => (d._type === 'link' && typeof d.href === 'string' && used.has(d._key) ? [d.href] : []));
    out.push({
      style: typeof b.style === 'string' ? b.style : 'normal',
      listItem: typeof b.listItem === 'string',
      text: children.map((c) => (typeof c.text === 'string' ? c.text : '')).join(''),
      links,
    });
  }
  return out;
}

// Chinese and Japanese put no spaces between words, so each of their
// characters counts as one word, as word processors count them.
const CJK = '\\p{Script=Han}\\p{Script=Hiragana}\\p{Script=Katakana}';
const WORD = new RegExp(`[${CJK}]|[^\\s${CJK}]+`, 'gu');
const IS_CJK = new RegExp(`[${CJK}]`, 'u');

export function countWords(text: string): number {
  return (text.match(WORD) ?? []).filter((w) => /[\p{L}\p{N}]/u.test(w)).length;
}

export function sentences(text: string): string[] {
  return text
    .split(/(?<=[.!?…])\s+|(?<=[。！？])/u)
    .map((s) => s.trim())
    .filter((s) => countWords(s) > 0);
}

// Whole-word, case-insensitive matches; letters on either side mean another
// word, except next to Chinese or Japanese, which has no word breaks to check.
function keywordPattern(keyword: string): RegExp | null {
  const k = keyword.trim().replace(/\s+/g, ' ');
  if (!k) return null;
  const escaped = k.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/ /g, '\\s+');
  const before = IS_CJK.test(k[0] ?? '') ? '' : '(?<![\\p{L}\\p{N}])';
  const after = IS_CJK.test(k.at(-1) ?? '') ? '' : '(?![\\p{L}\\p{N}])';
  return new RegExp(`${before}${escaped}${after}`, 'giu');
}

const countMatches = (text: string, pattern: RegExp | null) => (pattern ? (text.match(pattern)?.length ?? 0) : 0);

export function countKeyword(text: string, keyword: string): number {
  return countMatches(text, keywordPattern(keyword));
}

export function metrics(body: readonly PTObject[]): Metrics {
  return blockMetrics(textBlocks(body));
}

function blockMetrics(blocks: TextBlock[]): Metrics {
  const words = blocks.reduce((n, b) => n + countWords(b.text), 0);
  const characters = blocks.reduce((n, b) => n + [...b.text].length, 0);
  return { words, characters, readingMinutes: words === 0 ? 0 : Math.ceil(words / WORDS_PER_MINUTE) };
}

function lengthCheck(id: string, label: string, value: string, range: { min: number; max: number }): Check {
  const n = value.length;
  if (n < range.min) return { id, status: 'warn', message: `${label} is short: ${n} characters. Aim for ${range.min} to ${range.max}.` };
  if (n > range.max) return { id, status: 'warn', message: `${label} is long: ${n} characters. Search results cut it after about ${range.max}.` };
  return { id, status: 'good', message: `${label} length is good: ${n} characters.` };
}

function keywordChecks(input: AnalysisInput, seoTitle: string, blocks: TextBlock[], words: number): Check[] {
  const k = input.keyword.trim();
  const checks: Check[] = [];
  const pattern = keywordPattern(k);
  const has = (text: string) => countMatches(text, pattern) > 0;
  checks.push(
    has(seoTitle)
      ? { id: 'keyword-title', status: 'good', message: 'The focus keyword is in the SEO title.' }
      : { id: 'keyword-title', status: 'bad', message: 'Add the focus keyword to the SEO title.' },
  );
  checks.push(
    has(input.description)
      ? { id: 'keyword-description', status: 'good', message: 'The focus keyword is in the description.' }
      : { id: 'keyword-description', status: 'warn', message: 'Add the focus keyword to the description.' },
  );
  const slugKeyword = slugify(k);
  const slugForms = [...new Set([slugKeyword, slugifyKept(k)].filter((form) => form !== ''))];
  // A keyword with no letters has no slug form to look for; accented keywords
  // count in both their kept spelling and the accent-free suggestion.
  if (slugForms.length > 0) {
    const stored = canonicalSlug(input.slug) ?? input.slug;
    checks.push(
      slugForms.some((form) => `-${stored}-`.includes(`-${form}-`))
        ? { id: 'keyword-slug', status: 'good', message: 'The focus keyword is in the slug.' }
        : { id: 'keyword-slug', status: 'warn', message: `Put the focus keyword in the slug, e.g. "${slugKeyword}".` },
    );
  }
  const intro = blocks.find((b) => headingLevel(b.style) === 0 && b.text.trim() !== '');
  checks.push(
    intro && has(intro.text)
      ? { id: 'keyword-intro', status: 'good', message: 'The focus keyword is in the first paragraph.' }
      : { id: 'keyword-intro', status: 'warn', message: 'Use the focus keyword in the first paragraph.' },
  );
  checks.push(
    blocks.some((b) => headingLevel(b.style) >= 2 && has(b.text))
      ? { id: 'keyword-heading', status: 'good', message: 'The focus keyword is in a subheading.' }
      : { id: 'keyword-heading', status: 'warn', message: 'Use the focus keyword in at least one subheading.' },
  );
  if (words > 0) {
    const uses = blocks.reduce((n, b) => n + countMatches(b.text, pattern), 0);
    const density = ((uses * countWords(k)) / words) * 100;
    const shown = `${uses} ${uses === 1 ? 'time' : 'times'}, ${density.toFixed(1)}% of the words`;
    if (uses === 0) checks.push({ id: 'keyword-density', status: 'bad', message: 'The body never uses the focus keyword.' });
    else if (density < DENSITY.min)
      checks.push({ id: 'keyword-density', status: 'warn', message: `The body uses the focus keyword rarely: ${shown}.` });
    else if (density > DENSITY.max)
      checks.push({ id: 'keyword-density', status: 'warn', message: `The body uses the focus keyword too often: ${shown}.` });
    else checks.push({ id: 'keyword-density', status: 'good', message: `The body uses the focus keyword ${shown}.` });
  }
  return checks;
}

function headingCheck(headings: Heading[], words: number): Check | null {
  if (headings.some((h) => h.level === 1)) {
    return { id: 'headings', status: 'warn', message: 'The body has a Heading 1. The entry title is already the page heading; use Heading 2.' };
  }
  // The entry title is the H1, so the first heading in the body should be an H2.
  let previous = 1;
  for (const { level, text } of headings) {
    if (level > previous + 1) {
      return { id: 'headings', status: 'warn', message: `Heading levels skip from H${previous} to H${level} at "${text}".` };
    }
    previous = level;
  }
  if (headings.length === 0) {
    return words >= MIN_BODY_WORDS
      ? { id: 'headings', status: 'warn', message: `${words} words and no subheadings. Break the text up with Heading 2.` }
      : null;
  }
  return { id: 'headings', status: 'good', message: 'Heading levels are in order.' };
}

function imageCheck(body: readonly PTObject[]): Check | null {
  const images = body.filter((b) => b._type === 'image');
  if (images.length === 0) return null;
  const missing = images.filter((b) => b.decorative !== true && (typeof b.alt !== 'string' || b.alt.trim() === '')).length;
  if (missing === 0) return { id: 'images', status: 'good', message: 'Every image has alt text or is marked decorative.' };
  return {
    id: 'images',
    status: 'bad',
    message: `${missing} of ${images.length} ${images.length === 1 ? 'image has' : 'images have'} no alt text. Describe ${missing === 1 ? 'it' : 'them'}, or mark ${missing === 1 ? 'it' : 'them'} decorative.`,
  };
}

function linkCheck(blocks: TextBlock[]): Check {
  const links = blocks.flatMap((b) => b.links);
  const external = links.filter((h) => /^[a-z][a-z0-9+.-]*:/i.test(h) || h.startsWith('//')).length;
  const internal = links.length - external;
  if (links.length === 0) return { id: 'links', status: 'warn', message: 'No links. Link to related pages on this site.' };
  if (internal === 0) return { id: 'links', status: 'warn', message: `${external} external ${external === 1 ? 'link' : 'links'} and none to this site. Link to related pages here.` };
  return { id: 'links', status: 'good', message: `${internal} ${internal === 1 ? 'link' : 'links'} to this site and ${external} external.` };
}

function readabilityChecks(blocks: TextBlock[]): Check[] {
  const checks: Check[] = [];
  const prose = blocks.filter((b) => headingLevel(b.style) === 0 && !b.listItem);
  const all = prose.flatMap((b) => sentences(b.text));
  if (all.length > 0) {
    const long = all.filter((s) => countWords(s) > LONG_SENTENCE_WORDS).length;
    const share = Math.round((long / all.length) * 100);
    checks.push(
      long / all.length > LONG_SENTENCE_SHARE
        ? { id: 'sentences', status: 'warn', message: `${share}% of sentences are over ${LONG_SENTENCE_WORDS} words. Keep it to a quarter or less.` }
        : { id: 'sentences', status: 'good', message: `Sentence length is good: ${share}% are over ${LONG_SENTENCE_WORDS} words.` },
    );
  }
  const longParagraphs = prose.filter((b) => countWords(b.text) > LONG_PARAGRAPH_WORDS).length;
  if (longParagraphs > 0) {
    checks.push({
      id: 'paragraphs',
      status: 'warn',
      message: `${longParagraphs} ${longParagraphs === 1 ? 'paragraph is' : 'paragraphs are'} over ${LONG_PARAGRAPH_WORDS} words. Split ${longParagraphs === 1 ? 'it' : 'them'} up.`,
    });
  }
  return checks;
}

// Checks run in the order the panel lists them: search appearance first, then
// keyword use, then the body.
export function analyze(input: AnalysisInput): { metrics: Metrics; checks: Check[] } {
  const blocks = textBlocks(input.body);
  const m = blockMetrics(blocks);
  const seoTitle = input.seoTitle.trim() || input.title.trim();
  const checks: Check[] = [lengthCheck('title-length', 'The SEO title', seoTitle, TITLE_RANGE)];
  const description = input.description.trim();
  checks.push(
    description
      ? lengthCheck('description-length', 'The description', description, DESCRIPTION_RANGE)
      : { id: 'description-length', status: 'warn', message: 'No description. The page uses the default description for its type or language, if the site has one.' },
  );
  if (input.keyword.trim()) checks.push(...keywordChecks(input, seoTitle, blocks, m.words));
  checks.push(
    m.words === 0
      ? { id: 'body-length', status: 'bad', message: 'The body is empty.' }
      : m.words < MIN_BODY_WORDS
        ? { id: 'body-length', status: 'warn', message: `The body is short: ${m.words} words. Aim for ${MIN_BODY_WORDS} or more.` }
        : { id: 'body-length', status: 'good', message: `Body length is good: ${m.words} words.` },
  );
  const headings = headingCheck(bodyHeadings(input.body), m.words);
  if (headings) checks.push(headings);
  const images = imageCheck(input.body);
  if (images) checks.push(images);
  if (m.words > 0) checks.push(linkCheck(blocks), ...readabilityChecks(blocks));
  return { metrics: m, checks };
}

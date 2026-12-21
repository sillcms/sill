/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { DEFAULT_STYLE, type SectionStyles, sectionStylesQuery, styleOptions } from './section-styles';
import { StyleSelect } from './SectionEditor';

const styles: SectionStyles = {
  theme: 'site',
  styles: { sectionCards: [{ key: 'diagram', label: 'Diagram', description: 'Cards joined by arrows.' }, { key: 'tiles', label: 'Tiles', description: '' }] },
};

test("the dropdown lists Default and the theme's styles for the section's type only", () => {
  expect(styleOptions('sectionCards', '', styles)).toEqual([
    { value: DEFAULT_STYLE, label: 'Default', description: '' },
    { value: 'diagram', label: 'Diagram', description: 'Cards joined by arrows.' },
    { value: 'tiles', label: 'Tiles', description: '' },
  ]);
  expect(styleOptions('sectionFaq', '', styles)).toEqual([{ value: DEFAULT_STYLE, label: 'Default', description: '' }]);
});

test('a saved style the theme no longer offers shows as "Not in this theme"; without the list it shows its key', () => {
  expect(styleOptions('sectionCards', 'terminal', styles).at(-1)).toEqual({
    value: 'terminal',
    label: 'Not in this theme',
    description: '“terminal” is not a style of this theme; the site shows the default look.',
  });
  expect(styleOptions('sectionCards', 'diagram', styles)).toHaveLength(3);
  expect(styleOptions('sectionCards', 'diagram', undefined)).toEqual([
    { value: DEFAULT_STYLE, label: 'Default', description: '' },
    { value: 'diagram', label: 'diagram', description: '' },
  ]);
});

const select = (value: string) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sectionStylesQuery.queryKey, styles);
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <StyleSelect type="sectionCards" value={value} onChange={() => {}} />
    </QueryClientProvider>,
  );
};

test('the Style dropdown shows the chosen style, Default for none, and a removed one as not in this theme', () => {
  expect(select('diagram')).toContain('Diagram');
  expect(select('diagram')).toContain('Cards joined by arrows.');
  expect(select('')).toContain('Default');
  expect(select('terminal')).toContain('Not in this theme');
});

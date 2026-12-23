/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { SectionCard } from './SectionEditor';

const noop = () => {};
const card = (editable: boolean, block: Record<string, unknown>) =>
  renderToStaticMarkup(
    <SectionCard
      block={block}
      index={0}
      total={2}
      editable={editable}
      lifted={false}
      dropEdge={null}
      instructionsId="i"
      onChange={noop}
      onAnchorTaken={() => false}
      onHandleKey={noop}
      onHandleBlur={noop}
      onMove={noop}
      onDuplicate={noop}
      onDelete={noop}
      onDragStart={noop}
      onDragEnd={noop}
      onDragOver={noop}
      onDrop={noop}
    />,
  );

const hero = { _type: 'sectionHero', _key: 'h', heading: 'Welcome', subheading: 'Hi', buttons: [], settings: { hidden: true } };

test('an editor sees the hero fields and every section control', () => {
  const html = card(true, hero);
  for (const name of ['Heading', 'Subheading', 'Image', 'Buttons', 'Choose image', 'Add button']) expect(html).toContain(name);
  for (const label of ['Move Hero section, position 1 of 2', 'Move Hero up', 'Duplicate Hero', 'Collapse Hero', 'Hero settings', 'Delete Hero'])
    expect(html).toContain(`aria-label="${label}"`);
  expect(html).toContain('draggable="true"');
  expect(html).toContain('Hidden on site');
});

test('a reader with only entries:read sees the section read-only, with no add, drag or settings controls', () => {
  const html = card(false, hero);
  expect(html).toContain('Welcome');
  expect(html).toContain('readOnly');
  expect(html).toContain('Hidden on site');
  expect(html).not.toContain('draggable');
  expect(html).not.toContain('<button');
});

test('a collapsed section shows its one-line summary instead of its fields, and a reader sees the fields', () => {
  const html = card(true, { ...hero, collapsed: true });
  expect(html).toContain('Welcome');
  expect(html).not.toContain('Subheading');
  expect(html).toContain('aria-expanded="false"');
  expect(card(false, { ...hero, collapsed: true })).toContain('Subheading');
});

test('an install section edits a label and a command per row, and flags a command over 300 characters', () => {
  const install = { _type: 'sectionInstall', _key: 'i', heading: 'Install', commands: [{ label: 'Docker', command: 'docker compose up' }, { command: 'x'.repeat(301) }] };
  const html = card(true, install);
  for (const name of ['Heading', 'Intro', 'Commands', 'Label', 'Command', 'Add command', 'docker compose up']) expect(html).toContain(name);
  expect(html).toContain('Command must be at most 300 characters.');
  expect(html).not.toContain('Add at least one command');
});

test('every section edits an optional label above its heading, and flags one over 80 characters', () => {
  const html = card(true, { ...hero, label: 'Why Sill' });
  expect(html).toContain('Why Sill');
  expect(html.indexOf('>Label<')).toBeGreaterThan(-1);
  expect(html.indexOf('>Label<')).toBeLessThan(html.indexOf('>Heading<'));
  expect(html).not.toContain('Label must be at most');
  expect(card(true, { ...hero, label: 'x'.repeat(81) })).toContain('Label must be at most 80 characters.');
  expect(card(false, { ...hero, label: 'Why Sill' })).toContain('Why Sill');
});

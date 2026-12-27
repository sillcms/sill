import { expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { ScheduledChange } from './ScheduledChange';

const draft = { status: 'published', has_draft: true } as const;
const actions = { onSchedule: () => undefined, onCancel: () => undefined };

test('only a published entry with a working draft gets the notice', () => {
  expect(renderToStaticMarkup(<ScheduledChange entry={{ status: 'draft' }} timeZone="UTC" busy={false} />)).toBe('');
  expect(renderToStaticMarkup(<ScheduledChange entry={{ status: 'published' }} timeZone="UTC" busy={false} />)).toBe('');
  const html = renderToStaticMarkup(<ScheduledChange entry={draft} timeZone="UTC" busy={false} {...actions} />);
  expect(html).toContain('Your saved changes are not live yet');
  expect(html).toContain('Schedule changes');
  expect(html).not.toContain('Cancel schedule');
});

test('a scheduled change keeps the live version explicit and offers reschedule and cancel', () => {
  const html = renderToStaticMarkup(<ScheduledChange entry={{ ...draft, draft_publish_at: '2027-01-18T11:45:00Z' }} timeZone="Asia/Jerusalem" busy={false} {...actions} />);
  expect(html).toContain('Changes go live');
  expect(html).toContain('13:45');
  expect(html).toContain('Asia/Jerusalem');
  expect(html).toContain('The current version stays live');
  expect(html).toContain('Reschedule');
  expect(html).toContain('Cancel schedule');
});

test('a paused schedule never promises automatic publication', () => {
  const html = renderToStaticMarkup(<ScheduledChange entry={{ ...draft, draft_publish_at: '2027-01-18T11:45:00Z', draft_needs_review: true }} timeZone="UTC" busy={false} {...actions} />);
  expect(html).toContain('Scheduled changes need review');
  expect(html).toContain('Publication is paused');
  expect(html).not.toContain('Changes go live');
});

test('readers get no publishing controls and pending writes disable both actions', () => {
  const entry = { ...draft, draft_publish_at: '2027-01-18T11:45:00Z' };
  const readonly = renderToStaticMarkup(<ScheduledChange entry={entry} timeZone="UTC" busy={false} />);
  expect(readonly).not.toContain('<button');
  const pending = renderToStaticMarkup(<ScheduledChange entry={entry} timeZone="UTC" busy={true} {...actions} />);
  expect(pending.match(/aria-disabled="true"/g)).toHaveLength(2);
  const blocked = renderToStaticMarkup(<ScheduledChange entry={entry} timeZone="UTC" busy={false} disabled {...actions} />);
  expect(blocked.match(/ disabled=""/g)).toHaveLength(2);
});

/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import type { ReviewThread } from '../review';
import { Thread } from './CommentsPanel';

const comment = (i: number) => ({
  id: `c${i}`,
  author_id: 'u1',
  author_name: 'Erin Editor',
  body: `Comment ${i}`,
  created_at: '2026-12-11T10:00:00Z',
});

const thread = (over: Partial<ReviewThread>): ReviewThread => ({
  id: 't1',
  entry_id: 'e1',
  anchor: { block_id: 'b', quote: 'first paragraph', start: 4, end: 19 },
  state: 'open',
  created_by: 'u1',
  created_by_name: 'Erin Editor',
  created_at: '2026-12-11T10:00:00Z',
  resolved_by: null,
  resolved_at: null,
  comment_count: 1,
  comments: [comment(1)],
  ...over,
});

const render = (t: ReviewThread) =>
  renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <Thread entryId="e1" thread={t} active={false} onSelect={() => {}} onAnnounce={() => {}} />
    </QueryClientProvider>,
  );

test('a thread is named by its state and quote, and an open one offers Resolve', () => {
  const html = render(thread({}));
  expect(html).toMatch(/<h3 id="[^"]+" class="ed-thread-h"><span class="ed-thread-state">Open<\/span>/);
  expect(html).toContain('“first paragraph”');
  expect(html).toContain('<strong>Erin Editor</strong>');
  expect(html).toContain('>Resolve</button>');
});

test('the API states of a changed, removed or resolved quote read as words', () => {
  expect(render(thread({ state: 'text_changed' }))).toContain('>Text changed</span>');
  expect(render(thread({ state: 'outdated' }))).toContain('>Text removed</span>');
  const resolved = render(thread({ state: 'resolved' }));
  expect(resolved).toContain('>Resolved</span>');
  expect(resolved).toContain('>Reopen</button>');
});

test('a thread with more comments than it carries says how many are shown', () => {
  const html = render(thread({ comment_count: 140, comments: Array.from({ length: 100 }, (_, i) => comment(i)) }));
  expect(html).toContain('Showing the newest 100 of 140');
  expect(render(thread({}))).not.toContain('Showing the newest');
});

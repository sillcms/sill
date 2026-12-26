/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { renderToStaticMarkup } from 'react-dom/server';
import type { ReviewThread } from '../review';
import { commentDrafts } from './comment-drafts';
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

const render = (t: ReviewThread, readOnly = false) =>
  renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <Thread entryId="e1" thread={t} readOnly={readOnly} active={false} onSelect={() => {}} onAnnounce={() => {}} />
    </QueryClientProvider>,
  );

test('a thread is named by its state and quote, and an open one offers Resolve', () => {
  const html = render(thread({}));
  expect(html).toMatch(/<h3 id="[^"]+" class="ed-thread-h"><span class="ed-thread-state">Open<\/span>/);
  expect(html).toContain('“first paragraph”');
  expect(html).toContain('<strong>Erin Editor</strong>');
  expect(html).toContain('>Resolve</button>');
});

test('someone who may not edit the entry reads a thread and cannot answer or resolve it', () => {
  expect(render(thread({}))).toContain('<textarea');
  const html = render(thread({}), true);
  expect(html).toContain('Comment 1');
  expect(html).not.toContain('<textarea');
  expect(html).not.toContain('>Resolve</button>');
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

test('a reply posted from a box that mounted after a restore leaves the box empty', async () => {
  commentDrafts.restore('e1', { replies: { t1: 'Kept reply' } });
  const realFetch = globalThis.fetch;
  const posted: unknown[] = [];
  globalThis.fetch = Object.assign(
    async (_input: string | URL | Request, init?: RequestInit) => {
      posted.push(JSON.parse(String(init?.body)));
      return new Response(JSON.stringify({ data: thread({}) }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    { preconnect: realFetch.preconnect },
  );
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const announced: string[] = [];
  try {
    await act(async () =>
      root.render(
        <QueryClientProvider client={new QueryClient()}>
          <Thread entryId="e1" thread={thread({})} active={false} onSelect={() => {}} onAnnounce={(t) => announced.push(t)} />
        </QueryClientProvider>,
      ),
    );
    const box = host.querySelector('textarea');
    expect(box?.value).toBe('Kept reply');
    const form = host.querySelector('form.ed-reply');
    await act(async () => {
      form?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    });
    await act(async () => {
      for (let i = 0; i < 10 && !announced.length; i++) await new Promise((r) => setTimeout(r, 5));
    });
    expect(posted).toEqual([{ body: 'Kept reply' }]);
    expect(announced).toContain('Reply posted.');
    expect(host.querySelector('textarea')?.value).toBe('');
    expect(commentDrafts.reply('e1', 't1')).toBe('');
  } finally {
    await act(async () => root.unmount());
    host.remove();
    globalThis.fetch = realFetch;
    commentDrafts.clearAll();
  }
});

/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import type { Fetcher } from '../api';
import type { Entry } from '../entries';
import { type ReviewThread, THREAD_PAGE, threadsQuery } from '../review';
import { Radio, RadioGroup } from '../ui/Choice';
import { sameSelection } from './comments';
import { commentTooLong, MoreThreads } from './CommentsPanel';
import { SendForm } from './ReviewDialog';
import { afterWrite, nextAnnouncement, reviewActions, statusWriteEndsReview } from './view';

// Complete typed fixtures: every required Entry and ReviewThread field is set.
function entry(fields: Partial<Entry>): Entry {
  return {
    id: 'e1',
    type: 'post',
    slug: 'casey-draft-post',
    lang: 'en',
    translation_group: 'g1',
    status: 'draft',
    title: 'Casey draft post',
    body: [],
    seo: {},
    created_at: '2026-12-01T09:00:00Z',
    updated_at: '2026-12-01T09:00:00Z',
    version: 3,
    translation_status: 'done',
    source_changed: false,
    comments_closed: false,
    excerpt: '',
    ...fields,
  };
}

const inReview = entry({
  review_state: 'in_review',
  review_note: 'Ready',
  reviewer_id: 'u-eve',
  reviewer_name: 'Eve Editor',
  review_submitted_by: 'u-casey',
  can_decide_review: true,
  can_withdraw_review: true,
});
const saved = entry({ version: 4, status: 'published' });

test('publishing, now or a working draft, ends the review round', () => {
  expect(statusWriteEndsReview('draft')).toBe(true);
  expect(statusWriteEndsReview({ status: 'published' })).toBe(true);
  expect(statusWriteEndsReview({ status: 'scheduled' })).toBe(false);
  expect(statusWriteEndsReview({ status: 'private' })).toBe(false);
});

test('a write that ended the round clears its badge and actions, and keeps the reviewer', () => {
  const ended = afterWrite(inReview, saved, true);
  expect(ended.version).toBe(4);
  expect(ended.review_state).toBe('draft');
  expect(ended.can_decide_review).toBe(false);
  expect(ended.can_withdraw_review).toBe(false);
  expect(ended.review_note).toBeUndefined();
  expect(ended.review_submitted_by).toBeUndefined();
  expect(ended.reviewer_name).toBe('Eve Editor');
  // An ordinary save keeps the review fields the response lacks.
  const kept = afterWrite(inReview, saved, false);
  expect(kept.review_state).toBe('in_review');
  expect(kept.can_decide_review).toBe(true);
});

test('an approved entry shows no Approve, and Request changes only in the More menu', () => {
  const approved = reviewActions({ review_state: 'approved', can_decide_review: true }, false);
  expect(approved.approve).toBe(false);
  expect(approved.decideButtons).toBe(false);
  expect(approved.requestChanges).toBe(true);
  const pending = reviewActions({ review_state: 'in_review', can_decide_review: true }, false);
  expect(pending.approve && pending.decideButtons).toBe(true);
  const outdated = reviewActions({ review_state: 'approval_outdated', can_decide_review: true }, false);
  expect(outdated.approve).toBe(true);
  expect(reviewActions({ review_state: 'in_review', can_decide_review: false }, false).requestChanges).toBe(false);
});

test('a publisher has Send for review in the More menu, which a phone can reach', () => {
  expect(reviewActions({ review_state: 'draft' }, true).sendInMore).toBe(true);
  // A writer who can't publish has it as the primary button instead.
  expect(reviewActions({ review_state: 'draft' }, false).sendInMore).toBe(false);
});

test('the same announcement twice in a row still changes the live region', () => {
  const first = nextAnnouncement('', 'Reply posted.');
  const second = nextAnnouncement(first, 'Reply posted.');
  const third = nextAnnouncement(second, 'Reply posted.');
  expect(first).toBe('Reply posted.');
  expect(second).not.toBe(first);
  expect(second.trim()).toBe('Reply posted.');
  expect(third).not.toBe(second);
});

test('a comment is started only on the selection it was pressed on', () => {
  const a = { index: 2, key: null, quote: 'first paragraph', start: 4, end: 19 };
  expect(sameSelection(a, { ...a, key: 'k1' })).toBe(true);
  expect(sameSelection(a, { ...a, start: 5, end: 20, quote: 'irst paragraph ' })).toBe(false);
  expect(sameSelection(a, { ...a, index: 3 })).toBe(false);
});

test('a comment one character over the limit cannot be posted', () => {
  expect(commentTooLong('x'.repeat(5000))).toBe(false);
  expect(commentTooLong('x'.repeat(5001))).toBe(true);
});

const thread = (i: number): ReviewThread => ({
  id: `t${i}`,
  entry_id: 'e1',
  anchor: { block_id: 'b1', quote: 'first paragraph', start: 4, end: 19 },
  state: 'open',
  created_by: 'u-eve',
  created_by_name: 'Eve Editor',
  created_at: '2026-12-01T09:00:00Z',
  resolved_by: null,
  resolved_at: null,
  comment_count: 0,
  comments: [],
});
const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });

function fakeFetch(pages: Record<string, ReviewThread[]>) {
  const urls: string[] = [];
  const fetcher: Fetcher = async (url) => {
    urls.push(url);
    const page = pages[url];
    if (!page) throw new Error(`unexpected ${url}`);
    return json({ data: page });
  };
  return { urls, fetcher };
}

test('threads load at the largest page and say when more exist', async () => {
  const base = '/api/v1/admin/entries/e1/review/threads';
  const full = Array.from({ length: THREAD_PAGE }, (_, i) => thread(i));
  const more = fakeFetch({ [`${base}?limit=100`]: full, [`${base}?limit=1&offset=100`]: [thread(100)] });
  expect(await new QueryClient().fetchQuery(threadsQuery('e1', more.fetcher))).toEqual({ items: full, more: true });
  const exact = fakeFetch({ [`${base}?limit=100`]: full, [`${base}?limit=1&offset=100`]: [] });
  expect((await new QueryClient().fetchQuery(threadsQuery('e1', exact.fetcher))).more).toBe(false);
  const few = fakeFetch({ [`${base}?limit=100`]: [thread(1)] });
  expect(await new QueryClient().fetchQuery(threadsQuery('e1', few.fetcher))).toEqual({ items: [thread(1)], more: false });
  expect(few.urls).toHaveLength(1);
  expect(renderToStaticMarkup(<MoreThreads />)).toContain('Showing the oldest 100 threads');
});

const sendForm = (current: { id: string; name: string } | null) =>
  renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <SendForm current={current} onSend={async () => {}} />
    </QueryClientProvider>,
  );

test('"No one in particular" is offered only while no reviewer is assigned', () => {
  expect(sendForm(null)).toContain('No one in particular');
  const assigned = sendForm({ id: 'u-eve', name: 'Eve Editor' });
  expect(assigned).not.toContain('No one in particular');
  expect(assigned).toContain('Eve Editor');
});

test('the assigned reviewer is a full-row choice with an isolated name and assignment context', () => {
  const html = sendForm({ id: 'u-eve', name: 'דנה לוי' });
  expect(html).toContain('class="ui-opt"');
  expect(html).toContain('<bdi>דנה לוי</bdi>');
  expect(html).toContain('Currently assigned reviewer');
});

test('a radio group carries aria-invalid and aria-describedby', () => {
  const html = renderToStaticMarkup(
    <RadioGroup label="Reviewer" aria-invalid aria-describedby="err-1">
      <Radio value="a">A</Radio>
    </RadioGroup>,
  );
  expect(html).toMatch(/role="radiogroup"[^>]*aria-invalid="true"|aria-invalid="true"[^>]*role="radiogroup"/);
  expect(html).toContain('aria-describedby="err-1"');
});

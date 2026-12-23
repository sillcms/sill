/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { commentDrafts } from './comment-drafts';

const anchor = { block_id: 'b1', quote: 'text', start: 0, end: 4 };

test('unposted comment text is captured per entry and restored', () => {
  commentDrafts.clearAll();
  expect(commentDrafts.snapshot('e1')).toBeNull();
  commentDrafts.setThread('e1', anchor, 'A new thread');
  commentDrafts.setReply('e1', 't1', 'A reply');
  commentDrafts.setReply('e1', 't2', '   ');
  const snap = commentDrafts.snapshot('e1');
  expect(snap).toEqual({ thread: { anchor, body: 'A new thread' }, replies: { t1: 'A reply' } });
  expect(commentDrafts.snapshot('e2')).toBeNull();
  commentDrafts.clearAll();
  const before = commentDrafts.epoch();
  commentDrafts.restore('e1', snap ?? { replies: {} });
  expect(commentDrafts.reply('e1', 't1')).toBe('A reply');
  expect(commentDrafts.thread('e1')?.body).toBe('A new thread');
  expect(commentDrafts.epoch()).toBe(before + 1);
  commentDrafts.setReply('e1', 't1', '');
  commentDrafts.clearThread('e1');
  expect(commentDrafts.snapshot('e1')).toBeNull();
});

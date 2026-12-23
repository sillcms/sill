import type { ThreadAnchor } from '../review';

// Comment text typed but not posted, per entry: the new-thread composer and
// each thread's reply box. The session-end hook reads it into the kept draft,
// and a restore puts it back.
export type CommentDrafts = { thread?: { anchor: ThreadAnchor; body: string }; replies: Record<string, string> };

type Entry = { thread?: { anchor: ThreadAnchor; body: string }; replies: Map<string, string> };
const entries = new Map<string, Entry>();
let epoch = 0;
const listeners = new Set<() => void>();

const of = (entryId: string): Entry => {
  let e = entries.get(entryId);
  if (!e) {
    e = { replies: new Map() };
    entries.set(entryId, e);
  }
  return e;
};

export const commentDrafts = {
  setThread(entryId: string, anchor: ThreadAnchor, body: string) {
    if (body.trim() === '') delete of(entryId).thread;
    else of(entryId).thread = { anchor, body };
  },
  clearThread(entryId: string) {
    delete of(entryId).thread;
  },
  setReply(entryId: string, threadId: string, body: string) {
    const e = of(entryId);
    if (body.trim() === '') e.replies.delete(threadId);
    else e.replies.set(threadId, body);
  },
  reply: (entryId: string, threadId: string): string => entries.get(entryId)?.replies.get(threadId) ?? '',
  thread: (entryId: string) => entries.get(entryId)?.thread,
  snapshot(entryId: string): CommentDrafts | null {
    const e = entries.get(entryId);
    if (!e || (!e.thread && e.replies.size === 0)) return null;
    return { ...(e.thread && { thread: e.thread }), replies: Object.fromEntries(e.replies) };
  },
  // Whether text typed here now differs from what drafts would put in the same box.
  typedOver(entryId: string, drafts: CommentDrafts): boolean {
    const e = entries.get(entryId);
    if (!e) return false;
    if (drafts.thread && e.thread && e.thread.body !== drafts.thread.body) return true;
    return Object.entries(drafts.replies).some(([id, body]) => e.replies.has(id) && e.replies.get(id) !== body);
  },
  // drafts with the text typed here now in place of theirs.
  keepTyped(entryId: string, drafts: CommentDrafts): CommentDrafts {
    const typed = commentDrafts.snapshot(entryId);
    return typed ? { ...drafts, ...typed, replies: { ...drafts.replies, ...typed.replies } } : drafts;
  },
  // Puts kept text back; mounted reply boxes pick it up through the epoch.
  restore(entryId: string, drafts: CommentDrafts) {
    const e = of(entryId);
    if (drafts.thread) e.thread = drafts.thread;
    for (const [id, body] of Object.entries(drafts.replies)) e.replies.set(id, body);
    epoch++;
    for (const l of listeners) l();
  },
  clear(entryId: string) {
    entries.delete(entryId);
  },
  clearAll() {
    entries.clear();
  },
  epoch: () => epoch,
  subscribe(l: () => void) {
    listeners.add(l);
    return () => listeners.delete(l);
  },
};

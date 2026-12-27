import { holder, withoutPublishing } from '../test-capabilities';
import { describe, expect, test } from 'bun:test';
import { ApiError } from '../api';
import { StaleVersionError } from '../entry-save';
import {
  CHANGED_ELSEWHERE,
  canEditBody,
  canPickTags,
  canPublish,
  canSchedule,
  canLivePreview,
  canSetAuthor,
  canSharePreview,
  entryStage,
  fileName,
  hiddenFromSearch,
  notSavedText,
  primaryAction,
  publishDateText,
  reviewBadge,
  saveStateText,
  searchPath,
  seoCount,
  withNoindex,
} from './view';

const idle = { saving: false, dirty: false, conflict: false, failed: false, versioned: true, status: 'draft' as const, hasDraft: false, publishing: false };

describe('saveStateText', () => {
  test('reads saved once nothing is pending', () => {
    expect(saveStateText(idle)).toBe('Saved to draft');
  });
  test('a published entry without a working draft no longer claims it is saved to draft', () => {
    expect(saveStateText({ ...idle, status: 'published', hasDraft: false })).toBe('Published');
    expect(saveStateText({ ...idle, status: 'published', hasDraft: true })).toBe('Saved to draft');
  });
  test('publication progress never hides unsaved edits or a failure', () => {
    expect(saveStateText({ ...idle, publishing: true })).toBe('Publishing…');
    expect(saveStateText({ ...idle, publishing: true, dirty: true })).toBe('Unsaved changes');
    expect(saveStateText({ ...idle, publishing: true, failed: true })).toBe('Autosave failed');
  });
  test('a conflict outranks a save in flight', () => {
    expect(saveStateText({ ...idle, conflict: true, saving: true })).toBe('Not saved: changed elsewhere');
  });
  test('saving, failed and dirty in that order', () => {
    expect(saveStateText({ ...idle, saving: true, dirty: true })).toBe('Saving…');
    expect(saveStateText({ ...idle, failed: true, dirty: true })).toBe('Autosave failed');
    expect(saveStateText({ ...idle, dirty: true })).toBe('Unsaved changes');
  });
  test('without versions only Ctrl+S saves', () => {
    expect(saveStateText({ ...idle, dirty: true, versioned: false })).toBe('Unsaved: Ctrl+S saves');
  });
});

describe('seoCount', () => {
  test('matches the board for a short description', () => {
    expect(seoCount(88, 160, 'description')).toEqual({ text: '88 of 160 characters · could say more', tone: 'warn' });
  });
  test('a title of 31 is fine', () => {
    expect(seoCount(31, 60, 'title')).toEqual({ text: '31 of 60 characters', tone: 'ok' });
  });
  test('over the limit and empty', () => {
    expect(seoCount(61, 60, 'title').tone).toBe('over');
    expect(seoCount(0, 160, 'description').tone).toBe('ok');
  });
});

test('searchPath shows the host and slug', () => {
  expect(searchPath('https://cafelune.example/', 'winter-menu')).toBe('cafelune.example › winter-menu');
  expect(searchPath(undefined, 'a')).toBe('your-site › a');
  expect(searchPath('not a url', '')).toBe('your-site');
});

describe('robots', () => {
  test('noindex is found among other directives', () => {
    expect(hiddenFromSearch('noindex, follow')).toBe(true);
    expect(hiddenFromSearch('index, follow')).toBe(false);
    expect(hiddenFromSearch('')).toBe(false);
  });
  test('toggling keeps the other directives', () => {
    expect(withNoindex('nofollow', true)).toBe('noindex, nofollow');
    expect(withNoindex('noindex, nofollow', false)).toBe('nofollow');
    expect(withNoindex('noindex', false)).toBe('');
  });
});

describe('canLivePreview', () => {
  test('follows the live preview API: entries:read and the right to edit this entry', () => {
    expect(canLivePreview({ author_id: 'u2', status: 'published' }, { id: 'u1', ...holder('editor') })).toBe(true);
    expect(canLivePreview({ author_id: 'u1', status: 'draft' }, { id: 'u1', ...holder('author') })).toBe(true);
    expect(canLivePreview({ author_id: 'u2', status: 'draft' }, { id: 'u1', ...holder('author') })).toBe(false);
    expect(canLivePreview({ author_id: 'u1', status: 'published' }, { id: 'u1', ...holder('contributor') })).toBe(false);
  });

  test('a token without entries:read gets no toggle, even with edit rights', () => {
    const me = { id: 'u1', capabilities: ['entries:edit_any'], edits_own_published: true };
    expect(canLivePreview({ author_id: 'u1', status: 'draft' }, me)).toBe(false);
  });
});

describe('canSharePreview', () => {
  test('follows the preview link API', () => {
    expect(canSharePreview({ author_id: 'u1', status: 'draft' }, { id: 'u1', ...holder('contributor') })).toBe(true);
    expect(canSharePreview({ author_id: 'u1', status: 'published' }, { id: 'u1', ...holder('contributor') })).toBe(false);
    expect(canSharePreview({ author_id: 'u2', status: 'draft' }, { id: 'u1', ...holder('author') })).toBe(false);
    expect(canSharePreview({ author_id: 'u2', status: 'published' }, { id: 'u1', ...holder('editor') })).toBe(true);
  });

  test('a token with only entries:edit_any shares previews of its own entry, drafts and published', () => {
    const me = { id: 'u1', capabilities: ['entries:edit_any'], edits_own_published: true };
    expect(canSharePreview({ author_id: 'u1', status: 'draft' }, me)).toBe(true);
    expect(canSharePreview({ author_id: 'u1', status: 'published' }, me)).toBe(true);
  });

  test('a token with only entries:edit_any cannot share someone else\'s entry: the API wants authorship or publishing', () => {
    const me = { id: 'u1', capabilities: ['entries:edit_any'], edits_own_published: true };
    expect(canSharePreview({ author_id: 'u2', status: 'draft' }, me)).toBe(false);
  });

  test('a token with only entries:edit_own shares its own draft only when the session says published edits are allowed', () => {
    const base = { id: 'u1', capabilities: ['entries:edit_own'] };
    expect(canSharePreview({ author_id: 'u1', status: 'draft' }, { ...base, edits_own_published: false })).toBe(true);
    expect(canSharePreview({ author_id: 'u1', status: 'published' }, { ...base, edits_own_published: false })).toBe(false);
    expect(canSharePreview({ author_id: 'u1', status: 'published' }, { ...base, edits_own_published: true })).toBe(true);
  });

  test('a token with no edit or publish capability shares nothing', () => {
    const me = { id: 'u1', capabilities: ['entries:read'], edits_own_published: false };
    expect(canSharePreview({ author_id: 'u1', status: 'draft' }, me)).toBe(false);
  });
});

describe('canSetAuthor', () => {
  const colleagues = { author_id: 'u2' };
  const who = (...capabilities: string[]) => ({ id: 'u1', capabilities: ['entries:edit_own', ...capabilities], edits_own_published: true });
  const me = { id: 'u1', can_edit_entries: true };
  const ada = { id: 'u3', can_edit_entries: true };
  test('offers nobody who may not edit entries', () => {
    expect(canSetAuthor(colleagues, { ...ada, can_edit_entries: false }, who('entries:edit_any'))).toBe(false);
  });
  test('needs the right to edit every entry', () => {
    expect(canSetAuthor(colleagues, ada, who('entries:edit_any'))).toBe(true);
    expect(canSetAuthor({ author_id: 'u1' }, ada, who('entries:publish_own'))).toBe(false);
  });
  test('needs the right that the user would gain', () => {
    expect(canSetAuthor(colleagues, me, who('entries:edit_any'))).toBe(true);
    for (const kind of ['publish', 'delete']) {
      const own = who('entries:edit_any', `entries:${kind}_own`);
      expect(canSetAuthor(colleagues, me, own)).toBe(false);
      expect(canSetAuthor(colleagues, ada, own)).toBe(true);
      expect(canSetAuthor({ author_id: 'u1' }, me, own)).toBe(true);
      expect(canSetAuthor(colleagues, me, who('entries:edit_any', `entries:${kind}_own`, `entries:${kind}_any`))).toBe(true);
    }
  });
});

describe('canPublish', () => {
  const own = { author_id: 'u1' };
  test('follows the API roles', () => {
    expect(canPublish(own, { id: 'u2', ...holder('editor') })).toBe(true);
    expect(canPublish(own, { id: 'u1', ...holder('author') })).toBe(true);
    expect(canPublish(own, { id: 'u2', ...holder('author') })).toBe(false);
    expect(canPublish(own, { id: 'u1', ...holder('contributor') })).toBe(false);
  });
  test('is false when the session says publishing was withdrawn', () => {
    expect(canPublish(own, { id: 'u2', ...withoutPublishing('editor') })).toBe(false);
    expect(canPublish(own, { id: 'u1', ...withoutPublishing('author') })).toBe(false);
    expect(canPublish(own, { id: 'u2', ...holder('editor') })).toBe(true);
  });
});

test('a scheduled entry is edited only by who may publish it', () => {
  const scheduled = { author_id: 'u1', status: 'scheduled' as const };
  const draft = { author_id: 'u1', status: 'draft' as const };
  expect(canEditBody(scheduled, { id: 'u1', ...withoutPublishing('author') })).toBe(false);
  expect(canEditBody(scheduled, { id: 'u2', ...withoutPublishing('editor') })).toBe(false);
  expect(canEditBody(draft, { id: 'u1', ...withoutPublishing('author') })).toBe(true);
  expect(canEditBody(scheduled, { id: 'u1', ...holder('author') })).toBe(true);
  expect(canEditBody(scheduled, { id: 'u2', ...holder('editor') })).toBe(true);
  expect(canEditBody({ ...draft, can_save: false }, { id: 'u1', ...withoutPublishing('author') })).toBe(false);
});

describe('primaryAction', () => {
  test('a published entry publishes its working draft, only when it has one', () => {
    expect(primaryAction({ status: 'published', has_draft: true })).toEqual({ kind: 'publish-draft', label: 'Publish changes', disabled: false });
    expect(primaryAction({ status: 'published' })).toEqual({ kind: 'publish-draft', label: 'Publish changes', disabled: true });
  });
  test('drafts publish and scheduled entries publish now', () => {
    expect(primaryAction({ status: 'draft' }).label).toBe('Publish');
    expect(primaryAction({ status: 'scheduled' }).label).toBe('Publish now');
  });
});

test('entryStage maps every status', () => {
  expect(entryStage('scheduled')).toEqual({ tone: 'review', label: 'Scheduled' });
  expect(entryStage('trash').tone).toBe('trash');
});

test('publishDateText', () => {
  const format = new Intl.DateTimeFormat('en-GB', { dateStyle: 'medium', timeZone: 'UTC' });
  expect(publishDateText({ status: 'draft' }, format)).toBe('Not scheduled');
  expect(publishDateText({ status: 'scheduled', publish_at: '2026-12-24T10:00:00Z' }, format)).toBe('Scheduled for 24 Dec 2026');
  expect(publishDateText({ status: 'published', published_at: '2026-12-01T10:00:00Z' }, format)).toBe('Published 1 Dec 2026');
});

test('fileName takes the last path part', () => {
  expect(fileName('/media/2026/12/braise-pot.webp?v=2')).toBe('braise-pot.webp');
  expect(fileName('https://cdn.example/a%20b.png')).toBe('a b.png');
});

// #278 review findings 2 to 4.
describe('notSavedText', () => {
  test('names a stale version as changed elsewhere', () => {
    expect(notSavedText(new StaleVersionError(4))).toBe(CHANGED_ELSEWHERE);
  });
  test('passes the server detail on', () => {
    expect(notSavedText(new ApiError(409, 'slug is already used'))).toBe('Your changes were not saved: slug is already used');
  });
  test('covers a network failure and a save that sent nothing', () => {
    expect(notSavedText(new TypeError('fetch failed'))).toContain('could not reach the server');
    expect(notSavedText(undefined)).toBe('Your changes were not saved.');
  });
});

describe('canSchedule', () => {
  test('a live entry gets no schedule button, since a status schedule takes it off the site', () => {
    expect(canSchedule({ status: 'published' })).toBe(false);
    expect(canSchedule({ status: 'draft' })).toBe(true);
    expect(canSchedule({ status: 'scheduled' })).toBe(true);
  });
});

describe('canPickTags', () => {
  test('only roles that may list terms get the picker', () => {
    expect(canPickTags(holder('editor'))).toBe(true);
    expect(canPickTags(holder('administrator'))).toBe(true);
    expect(canPickTags(holder('author'))).toBe(false);
    expect(canPickTags(holder('contributor'))).toBe(false);
  });
});

test('reviewBadge names each open or decided review state and shows none for a draft', () => {
  expect(reviewBadge('in_review')?.label).toBe('In review');
  expect(reviewBadge('changes_requested')?.label).toBe('Changes requested');
  expect(reviewBadge('approved')?.label).toBe('Approved');
  expect(reviewBadge('approval_outdated')?.label).toBe('Approval out of date');
  expect(reviewBadge('draft')).toBeNull();
  expect(reviewBadge(undefined)).toBeNull();
});

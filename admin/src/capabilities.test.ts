/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { can } from './capabilities';
import { canQuickEdit } from './quick-edit';
import { canPublish, canSharePreview } from './editor/view';
import { navGroups } from './nav';
import { holder, withoutPublishing } from './test-capabilities';

const counts = { lang: 'en', pages: 1, posts: 1, assigned_to_me: null, open_comments: null };
const navIds = (who: { capabilities: string[] }) => navGroups(who, counts).flatMap((g) => g.items.map((i) => i.id));

// The navigation items whose screens call routes that answer 403 without a
// write or manage capability.
const WRITE_SCREENS = ['media', 'menus', 'terms', 'redirects', 'translations', 'settings', 'languages', 'users', 'security', 'publishing', 'tools'];

const own = { id: 'me' };
const mine = { author: { id: 'me', name: 'Me' }, author_id: 'me' };
const theirs = { author: { id: 'other', name: 'Other' }, author_id: 'other' };

// What each entry action does for each role, as the API answers it (auth.CanEditEntry,
// auth.CanPublishEntry): quickEdit own draft / own published / someone else's, publish own / someone else's.
const ROLES = {
  administrator: { quickEditOwnDraft: true, quickEditOwnPublished: true, quickEditOthers: true, publishOwn: true, publishOthers: true, tags: true, writeScreens: WRITE_SCREENS },
  editor: { quickEditOwnDraft: true, quickEditOwnPublished: true, quickEditOthers: true, publishOwn: true, publishOthers: true, tags: true, writeScreens: ['media', 'menus', 'terms', 'redirects', 'translations', 'publishing'] },
  author: { quickEditOwnDraft: true, quickEditOwnPublished: true, quickEditOthers: false, publishOwn: true, publishOthers: false, tags: false, writeScreens: ['media'] },
  contributor: { quickEditOwnDraft: true, quickEditOwnPublished: false, quickEditOthers: false, publishOwn: false, publishOthers: false, tags: false, writeScreens: [] },
} as const;

describe('navigation and entry actions from the session capabilities', () => {
  for (const [role, want] of Object.entries(ROLES)) {
    test(`${role}: write controls show only where the API allows them`, () => {
      const who = holder(role);
      const ids = navIds(who);
      for (const screen of WRITE_SCREENS) expect(ids.includes(screen), `${role} ${screen}`).toBe(want.writeScreens.some((s) => s === screen));

      const me = { ...own, ...who };
      expect(canQuickEdit({ status: 'draft', ...mine }, me)).toBe(want.quickEditOwnDraft);
      expect(canQuickEdit({ status: 'published', ...mine }, me)).toBe(want.quickEditOwnPublished);
      expect(canQuickEdit({ status: 'published', ...theirs }, me)).toBe(want.quickEditOthers);
      expect(canPublish(mine, me)).toBe(want.publishOwn);
      expect(canPublish(theirs, me)).toBe(want.publishOthers);
      expect(canSharePreview({ ...mine, status: 'published' }, me)).toBe(want.quickEditOwnPublished || want.publishOwn);
      expect(can(me, 'terms:manage')).toBe(want.tags);
    });
  }

  test('an author whose publishing was withdrawn cannot publish', () => {
    const me = { ...own, ...withoutPublishing('author') };
    expect(canPublish(mine, me)).toBe(false);
  });

  test('an author whose publishing was withdrawn keeps editing and sharing their own published entry', () => {
    const me = { ...own, ...withoutPublishing('author') };
    expect(canQuickEdit({ status: 'published', ...mine }, me)).toBe(true);
    expect(canSharePreview({ ...mine, status: 'published' }, me)).toBe(true);
  });

  test('a custom role shows what its permissions allow, whatever built-in role they resemble', () => {
    const reviewer = { ...own, capabilities: ['entries:read', 'entries:edit_own', 'entries:edit_any', 'menus:manage'], edits_own_published: false };
    expect(navIds(reviewer).filter((id) => WRITE_SCREENS.includes(id))).toEqual(['menus', 'translations']);
    expect(canQuickEdit({ status: 'published', ...theirs }, reviewer)).toBe(true);
    expect(canPublish(theirs, reviewer)).toBe(false);
    expect(canPublish(mine, reviewer)).toBe(false);

    const drafter = { ...own, capabilities: ['entries:read', 'entries:edit_own', 'media:upload', 'cache:purge_paths'], edits_own_published: false };
    expect(navIds(drafter).filter((id) => WRITE_SCREENS.includes(id))).toEqual(['media', 'publishing']);
    expect(canQuickEdit({ status: 'draft', ...mine }, drafter)).toBe(true);
    expect(canQuickEdit({ status: 'published', ...mine }, drafter)).toBe(false);
  });

  test('a token scoped to entries:read shows no write controls at all', () => {
    const me = { ...own, capabilities: ['entries:read'], edits_own_published: false };
    expect(navIds(me).filter((id) => WRITE_SCREENS.includes(id))).toEqual([]);
    expect(canQuickEdit({ status: 'draft', ...mine }, me)).toBe(false);
    expect(canPublish(mine, me)).toBe(false);
    expect(canSharePreview({ ...mine, status: 'draft' }, me)).toBe(false);
  });
});

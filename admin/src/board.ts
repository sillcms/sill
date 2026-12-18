import type { Entry, EntryListFilters, EntryReviewState } from './entries';

export const BOARD_PAGE_SIZE = 100;
export const REVIEW_COLUMN_STATES = ['in_review', 'changes_requested', 'approved', 'approval_outdated'] as const;

export const REVIEW_LABELS: Record<EntryReviewState, string> = {
  draft: 'Draft',
  in_review: 'In review',
  changes_requested: 'Changes requested',
  approved: 'Approved',
  approval_outdated: 'Approval outdated',
};

export function boardDraftFilters(lang?: string): EntryListFilters {
  return { page: 1, perPage: BOARD_PAGE_SIZE, status: 'draft', reviewState: 'draft', sort: '-updated_at', ...(lang && { lang }) };
}

export function boardReviewFilters(state: EntryReviewState, lang?: string): EntryListFilters {
  return { page: 1, perPage: BOARD_PAGE_SIZE, reviewState: state, sort: '-updated_at', ...(lang && { lang }) };
}

export function boardPublishedFilters(lang?: string): EntryListFilters {
  return { page: 1, perPage: BOARD_PAGE_SIZE, status: 'published', reviewState: 'draft', sort: '-publish_date', ...(lang && { lang }) };
}

const WEEK = 7 * 24 * 60 * 60 * 1000;

// The list API has no published-after filter, so the board keeps the recent
// rows from a newest-first published read.
export function publishedWithinWeek(entries: readonly Entry[], now: Date): Entry[] {
  const from = now.getTime() - WEEK;
  const to = now.getTime();
  return entries.filter((entry) => {
    if (!entry.published_at) return false;
    const at = Date.parse(entry.published_at);
    return at >= from && at <= to;
  });
}

export function newestFirst(entries: readonly Entry[]): Entry[] {
  return [...entries].sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at));
}

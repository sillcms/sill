import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight } from 'lucide-react';
import type { ReactNode } from 'react';
import { Button } from './Button';
import { pageItems, rangeText } from './helpers';

// Rows 44 px and up, hairline separators, the header on the sidebar tint.
// Mark a selected row with aria-selected="true" on its <tr>.
export function Table({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="ui-tbl-wrap">
      <table className="ui-tbl" aria-label={label}>
        {children}
      </table>
    </div>
  );
}

export type SortDirection = 'ascending' | 'descending';

// The arrow shows only on the sorted column.
export function SortHeader({
  children,
  sorted,
  onSort,
}: {
  children: ReactNode;
  sorted?: SortDirection;
  onSort: () => void;
}) {
  return (
    <th {...(sorted && { 'aria-sort': sorted })}>
      <button type="button" className="ui-sort" onClick={onSort}>
        {children}
        {sorted === 'ascending' && <ArrowUp size={12} className="ui-icon" aria-hidden />}
        {sorted === 'descending' && <ArrowDown size={12} className="ui-icon" aria-hidden />}
      </button>
    </th>
  );
}

export function Pagination({
  page,
  perPage,
  total,
  onPageChange,
  compact = false,
  busy = false,
}: {
  page: number;
  perPage: number;
  total: number;
  onPageChange: (page: number) => void;
  compact?: boolean;
  // True while the list still shows the previous page's rows (placeholderData).
  // Every button waits, so a second click cannot skip a page whose total is not
  // known yet.
  busy?: boolean;
}) {
  const pageCount = Math.max(1, Math.ceil(total / perPage));
  return (
    <nav className="ui-pager" aria-label="Pagination">
      <span className="ui-num">{rangeText(page, perPage, total)}</span>
      {compact ? (
        <div className="ui-pager-pages">
          <Button size="sm" disabled={busy || page <= 1} onClick={() => onPageChange(page - 1)}>
            Previous
          </Button>
          <Button size="sm" disabled={busy || page >= pageCount} onClick={() => onPageChange(page + 1)}>
            Next
          </Button>
        </div>
      ) : (
        <div className="ui-pager-pages">
          <Button
            size="sm"
            variant="ghost"
            aria-label="Previous page"
            disabled={busy || page <= 1}
            onClick={() => onPageChange(page - 1)}
          >
            <ChevronLeft size={14} className="ui-icon" aria-hidden />
          </Button>
          {pageItems(page, pageCount).map((item, i) =>
            item === 'gap' ? (
              <span key={`gap-${i}`} className="ui-pager-gap" aria-hidden>
                …
              </span>
            ) : (
              <Button
                key={item}
                size="sm"
                className="ui-pager-num"
                variant={item === page ? 'primary' : 'ghost'}
                aria-label={`Page ${item}`}
                {...(item === page && { 'aria-current': 'page' })}
                disabled={busy}
                onClick={() => onPageChange(item)}
              >
                {item}
              </Button>
            ),
          )}
          <Button
            size="sm"
            variant="ghost"
            aria-label="Next page"
            disabled={busy || page >= pageCount}
            onClick={() => onPageChange(page + 1)}
          >
            <ChevronRight size={14} className="ui-icon" aria-hidden />
          </Button>
        </div>
      )}
    </nav>
  );
}

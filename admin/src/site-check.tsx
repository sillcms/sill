import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { Link, useNavigate } from '@tanstack/react-router';
import type { Profile } from './api';
import { can } from './capabilities';
import {
  entriesToFix,
  flagCount,
  SEO_CHECK_PAGE_SIZE,
  type SeoCheckCode,
  type SeoCheckEntry,
  seoCheckCodes,
  seoCheckLabels,
  seoCheckQuery,
} from './seo-check';
import { Badge } from './ui/Badge';
import { EmptyState, LoadError, SkeletonRows } from './ui/Page';
import { Pagination, Table } from './ui/Table';

// The router sets aria-current="page" on a link it finds active, replacing
// ours; exact search matching keeps "All problems" from matching a filter.
const EXACT = { exact: true, includeSearch: true } as const;

const TYPE_LABELS: Record<SeoCheckEntry['type'], string> = { post: 'Post', page: 'Page' };

// The site check follows entries:read, not settings:manage: the API scopes the
// list to the caller's own entries when they may not edit every entry.
export function SiteCheckSection({ me, flag, page }: { me: Profile; flag: SeoCheckCode | undefined; page: number }) {
  return (
    <section className="sc" aria-labelledby="sc-title">
      <h2 id="sc-title">Search and AI search</h2>
      {can(me, 'entries:read') ? (
        <SiteCheck flag={flag} page={page} ownOnly={!can(me, 'entries:edit_any')} />
      ) : (
        <p className="pg-alert" role="alert">
          The site check lists entries, and your account may not read entries. Ask an administrator for access.
        </p>
      )}
    </section>
  );
}

function SiteCheck({ flag, page, ownOnly }: { flag: SeoCheckCode | undefined; page: number; ownOnly: boolean }) {
  const { data, isPending, isError, isPlaceholderData, refetch } = useQuery({
    ...seoCheckQuery({ flag, page }),
    placeholderData: keepPreviousData,
  });
  if (isError && !data) return <LoadError what="the site check" onRetry={() => void refetch()} />;
  const rows = data?.data ?? [];
  const total = data?.total ?? 0;
  let headline = 'Checking published entries…';
  if (data) headline = flag ? `${total} ${total === 1 ? 'entry' : 'entries'} with “${seoCheckLabels[flag]}”` : entriesToFix(total);
  return (
    <>
      <p className="sc-lead">
        <strong aria-live="polite">{headline}</strong>
        {data && (
          <span>
            {' '}
            Checked {data.checked} published {data.checked === 1 ? 'entry' : 'entries'}
            {ownOnly ? ' of yours' : ''}. Open one to fix it on its SEO tab.
          </span>
        )}
      </p>
      {data && (
        <ul className="sc-flags" aria-label="Problems">
          <li>
            <Link
              to="/settings/agents"
              search={{ page: 1 }}
              activeOptions={EXACT}
              className="sc-flag"
              aria-current={flag ? undefined : 'true'}
            >
              All problems
            </Link>
          </li>
          {seoCheckCodes
            .filter((code) => flagCount(data.summary, code) > 0 || code === flag)
            .map((code) => (
              <li key={code}>
                <Link
                  to="/settings/agents"
                  search={{ flag: code, page: 1 }}
                  activeOptions={EXACT}
                  className="sc-flag"
                  aria-current={code === flag ? 'true' : undefined}
                >
                  {seoCheckLabels[code]} <span className="sc-count">{flagCount(data.summary, code)}</span>
                </Link>
              </li>
            ))}
        </ul>
      )}
      <div className="pg-tbl pg-wide pg-stack">
        <Table label="Entries to fix">
          <thead>
            <tr>
              <th scope="col">Title</th>
              <th scope="col">Language</th>
              <th scope="col">Type</th>
              <th scope="col">Problems</th>
            </tr>
          </thead>
          <tbody aria-busy={isPlaceholderData}>
            {isPending && <SkeletonRows cols={4} />}
            {rows.map((row) => (
              <tr key={row.id} className="sc-row">
                <td>
                  <Link to="/entries/$id" params={{ id: row.id }} search={{ tab: 'seo' }} className="sc-open">
                    {row.title || 'Untitled'}
                  </Link>
                </td>
                <td data-label="Language">{row.lang.toUpperCase()}</td>
                <td data-label="Type">{TYPE_LABELS[row.type]}</td>
                <td data-label="Problems">
                  <ul className="sc-row-flags">
                    {row.flags.map((f) => (
                      <li key={f.code}>
                        <Badge tone="warn">{seoCheckLabels[f.code]}</Badge>
                      </li>
                    ))}
                  </ul>
                </td>
              </tr>
            ))}
          </tbody>
        </Table>
        {data && rows.length === 0 && (
          <EmptyState title="Nothing to fix">
            {flag ? 'No published entry has this problem.' : 'Every published entry has what search and AI answers need.'}
          </EmptyState>
        )}
      </div>
      {total > SEO_CHECK_PAGE_SIZE && (
        <SiteCheckPager flag={flag} page={page} total={total} disabled={isPlaceholderData} />
      )}
    </>
  );
}

function SiteCheckPager({ flag, page, total, disabled }: { flag: SeoCheckCode | undefined; page: number; total: number; disabled: boolean }) {
  const navigate = useNavigate();
  return (
    <Pagination
      page={page}
      perPage={SEO_CHECK_PAGE_SIZE}
      total={total}
      disabled={disabled}
      onPageChange={(next) => void navigate({ to: '/settings/agents', search: { flag, page: next } })}
    />
  );
}

import { useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { ChevronLeft, ChevronRight, Circle, FilePenLine, Layers, TriangleAlert } from 'lucide-react';
import { useMemo } from 'react';
import { z } from 'zod';
import { sessionQuery } from '../../api';
import { type CalendarItem, calendarDay, calendarDays, calendarItems, calendarLoad, calendarQuery, isCalendarDate, moveCalendar, scheduleTimeZone } from '../../calendar';
import { siteQuery } from '../../nav';
import { releaseListQuery } from '../../releases';
import { useContentLanguage } from '../../shell/Shell';
import { Button, IconButton } from '../../ui/Button';
import { Segmented } from '../../ui/Choice';
import { EmptyState, LoadError, Page, PageHeader, Toolbar } from '../../ui/Page';
import '../../calendar.css';

const day = z.string().refine(isCalendarDate);
export const Route = createFileRoute('/_app/calendar')({
  validateSearch: z.object({ date: day.optional().catch(undefined), view: z.enum(['month', 'week']).default('month').catch('month') }),
  component: CalendarPage,
});
const monthFormat = new Intl.DateTimeFormat(undefined, { month: 'long', year: 'numeric', timeZone: 'UTC' });
const dayFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', timeZone: 'UTC' });
const WEEKDAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];

function CalendarPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const { data: profile } = useSuspenseQuery(sessionQuery);
  const lang = useContentLanguage();
  const site = useQuery(siteQuery);
  const zone = scheduleTimeZone(site.data?.timezone, profile.time_zone);
  const today = calendarDay(new Date(), zone);
  const anchor = search.date ?? today;
  const days = calendarDays(anchor, search.view);
  const entries = useQuery(calendarQuery(days, lang));
  // One cached read of every scheduled release, shared with the Releases
  // screen: the list has no date filter yet (#604), and scheduled releases are few.
  const releases = useQuery(releaseListQuery('scheduled'));
  const time = useMemo(() => new Intl.DateTimeFormat(undefined, { timeZone: zone, hour: 'numeric', minute: '2-digit' }), [zone]);
  const load = calendarLoad(entries.status, releases.status);
  const byDay = calendarItems(entries.data ?? [], releases.data?.data ?? [], days, zone);
  const label = search.view === 'month' ? monthFormat.format(new Date(`${anchor}T12:00:00Z`)) : `${dayFormat.format(new Date(`${days[0]}T12:00:00Z`))} to ${dayFormat.format(new Date(`${days.at(-1)}T12:00:00Z`))}`;
  const changeDate = (date: string) => void navigate({ search: { ...search, date } });

  function event(item: CalendarItem) {
    const { at } = item;
    if (item.kind === 'release') {
      const { release } = item;
      const count = release.entry_count === 1 ? '1 entry' : `${release.entry_count} entries`;
      return <Link key={`release-${release.id}`} className="calendar-event" data-kind="release" to="/releases/$id" params={{ id: release.id }}>
        <Layers size={12} aria-hidden />
        <span><time dateTime={at}>{time.format(new Date(at))}</time> <bdi>{release.name}</bdi> · {count}<span className="ui-sr">. Release.</span></span>
      </Link>;
    }
    const { entry } = item;
    const kind = entry.draft_needs_review ? 'review' : entry.scheduled_kind === 'change' ? 'change' : 'new';
    return <Link key={entry.id} className="calendar-event" data-kind={kind} to="/entries/$id" params={{ id: entry.id }}>
      {kind === 'review' ? <TriangleAlert size={12} aria-hidden /> : kind === 'change' ? <FilePenLine size={12} aria-hidden /> : <Circle size={7} fill="currentColor" aria-hidden />}
      <span><time dateTime={at}>{time.format(new Date(at))}</time> <bdi>{entry.title}</bdi><span className="ui-sr">{kind === 'review' ? '. Scheduled change needs review.' : kind === 'change' ? '. Change to a live entry.' : '. First publication.'}</span></span>
    </Link>;
  }

  return <Page label="Publishing calendar" className="calendar-page">
    <PageHeader title="Calendar" sub={`Scheduled first publications, changes to live content and releases. Times are ${zone}.`} actions={<Link to="/entries" search={{ status: 'scheduled' }} className="ui-btn">Manage scheduled content</Link>} />
    <Toolbar>
      <h2 className="calendar-period" id="calendar-period" aria-live="polite">{label}</h2>
      <IconButton label={`Previous ${search.view}`} onClick={() => changeDate(moveCalendar(anchor, search.view, -1))}><ChevronLeft size={16} aria-hidden /></IconButton>
      <IconButton label={`Next ${search.view}`} onClick={() => changeDate(moveCalendar(anchor, search.view, 1))}><ChevronRight size={16} aria-hidden /></IconButton>
      <Button onClick={() => changeDate(today)}>Today</Button><span className="pg-grow" />
      <Segmented label="Calendar view" value={search.view} onValueChange={(view) => void navigate({ search: { ...search, view: view === 'week' ? 'week' : 'month' } })} options={[{ value: 'month', label: 'Month' }, { value: 'week', label: 'Week' }]} />
    </Toolbar>
    <div className="calendar-legend"><span><Circle size={7} fill="currentColor" aria-hidden /> First publication</span><span><FilePenLine size={12} aria-hidden /> Change to a live entry</span><span><TriangleAlert size={12} aria-hidden /> Needs review</span><span data-kind="release"><Layers size={12} aria-hidden /> Release: several entries together</span></div>
    {!load.grid ? (entries.isError || releases.isError ? <LoadError what="the publishing calendar" onRetry={() => { if (entries.isError) void entries.refetch(); if (releases.isError) void releases.refetch(); }} /> : <p role="status">Loading calendar…</p>) : <>
      {load.missing.entries === 'error' && <LoadError what="scheduled entries" onRetry={() => void entries.refetch()} />}
      {load.missing.releases === 'error' && <LoadError what="scheduled releases" onRetry={() => void releases.refetch()} />}
      {(load.missing.entries === 'pending' || load.missing.releases === 'pending') && <p role="status">Loading {load.missing.entries ? 'scheduled entries' : 'scheduled releases'}…</p>}
      <table className="calendar-month" aria-labelledby="calendar-period"><thead><tr>{WEEKDAYS.map((name) => <th scope="col" key={name}>{name}</th>)}</tr></thead><tbody>
        {Array.from({ length: days.length / 7 }, (_, week) => <tr key={week}>{days.slice(week * 7, week * 7 + 7).map((date) => {
          const items = byDay.get(date) ?? [];
          return <td key={date} data-outside={search.view === 'month' && date.slice(0, 7) !== anchor.slice(0, 7)} data-today={date === today}>
            <time className="calendar-day" dateTime={date}>{Number(date.slice(-2))}</time>
            <div className="calendar-day-events">{(search.view === 'month' ? items.slice(0, 3) : items).map(event)}</div>
            {search.view === 'month' && items.length > 3 && <Button size="sm" variant="ghost" onClick={() => void navigate({ search: { date, view: 'week' } })}>{items.length - 3} more</Button>}
          </td>;
        })}</tr>)}
      </tbody></table>
      <div className="calendar-agenda">{days.filter((date) => byDay.has(date)).map((date) => <section key={date}><h3><time dateTime={date}>{dayFormat.format(new Date(`${date}T12:00:00Z`))}{date === today && ' · Today'}</time></h3>{byDay.get(date)?.map(event)}</section>)}</div>
      {load.empty && byDay.size === 0 && <EmptyState title="Nothing scheduled in this period"><p>Schedule an entry or a working-draft update in its editor, or schedule a release, and it will appear here.</p></EmptyState>}
    </>}
  </Page>;
}

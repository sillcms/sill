import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, useBlocker, useRouter } from '@tanstack/react-router';
import { Bell } from 'lucide-react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { applyServerErrors } from '../../form-errors';
import { formatDateTime } from '../../format';
import { markNotificationsRead, NOTIFICATION_PAGE_SIZE, notificationKeys, notificationListQuery, notificationPreferencesQuery, NotificationSettingsSchema, notificationSettingsValues, saveNotificationPreferences, type NotificationPreferences, type NotificationSettingsValues } from '../../notifications';
import { safeReturnPath } from '../../return-path';
import { showToast } from '../../toast';
import { Button } from '../../ui/Button';
import { Switch } from '../../ui/Choice';
import { Field, FormAlert, Input } from '../../ui/Field';
import { Dialog } from '../../ui/Overlay';
import { EmptyState, LoadError, Page, PageHeader, PrevNext, Toolbar } from '../../ui/Page';
import { Select } from '../../ui/Select';
import { TabPanel, Tabs } from '../../ui/Tabs';
import '../../notifications.css';

const Search = z.object({ page: z.number().int().positive().default(1).catch(1), unread: z.boolean().default(false).catch(false), view: z.enum(['inbox', 'preferences']).default('inbox').catch('inbox') });
export const Route = createFileRoute('/_app/notifications')({ validateSearch: Search, component: NotificationsPage });

function NotificationsPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const router = useRouter();
  const queryClient = useQueryClient();
  const inbox = useQuery({ ...notificationListQuery(search.page, search.unread), enabled: search.view === 'inbox' });
  const preferences = useQuery({ ...notificationPreferencesQuery, enabled: search.view === 'preferences' });
  const mark = useMutation({
    mutationFn: (ids: string[] | undefined) => markNotificationsRead(ids),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: notificationKeys.all }),
    meta: { errorMessage: 'Could not mark notifications read.' },
  });
  return <Page label="Notifications" className="notification-page">
    <PageHeader title="Notifications" sub="Updates for your account, with email preferences you control." actions={search.view === 'inbox' && !!inbox.data?.unread_count && <Button busy={mark.isPending} onClick={() => mark.mutate(undefined)}>Mark all read</Button>} />
    <Tabs label="Notification views" tabs={[{ value: 'inbox', label: 'Inbox' }, { value: 'preferences', label: 'Email preferences' }]} value={search.view} onValueChange={(view) => void navigate({ search: { ...search, view: view === 'preferences' ? 'preferences' : 'inbox', page: 1 } })} >
    <TabPanel value={search.view}>
    {search.view === 'preferences' ? preferences.isPending ? <p role="status">Loading preferences…</p> : preferences.isError ? <LoadError what="notification preferences" onRetry={() => void preferences.refetch()} /> : <PreferencesForm initial={preferences.data} /> : <>
      <Toolbar><Select label="Show notifications" value={search.unread ? 'unread' : 'all'} onValueChange={(value) => void navigate({ search: { ...search, unread: value === 'unread', page: 1 } })} options={[{ value: 'all', label: 'All notifications' }, { value: 'unread', label: 'Unread only' }]} /><span className="pg-grow" /><span className="ui-help" role="status">{inbox.data ? `${inbox.data.unread_count} unread` : 'Loading…'}</span></Toolbar>
      {inbox.isPending ? <p role="status">Loading notifications…</p> : inbox.isError ? <LoadError what="notifications" onRetry={() => void inbox.refetch()} /> : inbox.data.items.length === 0 ? <EmptyState title={search.unread ? 'No unread notifications' : 'No notifications yet'}><Bell size={24} aria-hidden /><p>Account updates will appear here.</p></EmptyState> : <ul className="notification-list">
        {inbox.data.items.slice(0, NOTIFICATION_PAGE_SIZE).map((item) => <li key={item.id} className="notification-item" data-unread={item.read_at === null}>
          <div className="notification-copy">
            <strong>{item.read_at === null && <span className="notification-dot" aria-label="Unread" />}{item.link ? <a href={safeReturnPath(item.link)} onClick={(event) => {
              if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
              event.preventDefault(); void router.navigate({ href: safeReturnPath(item.link) });
            }}><bdi>{item.title}</bdi></a> : <bdi>{item.title}</bdi>}</strong>
            {item.body && <p dir="auto">{item.body}</p>}
            <time dateTime={item.created_at}>{formatDateTime(item.created_at)}</time>
          </div>
          {item.read_at === null && <Button size="sm" busy={mark.isPending} onClick={() => mark.mutate([item.id])} aria-label={`Mark ${item.title} as read`}>Mark read</Button>}
        </li>)}
      </ul>}
      <PrevNext label={`Page ${search.page}`} onPrev={() => void navigate({ search: { ...search, page: search.page - 1 } })} onNext={() => void navigate({ search: { ...search, page: search.page + 1 } })} busy={inbox.isFetching} prevDisabled={search.page === 1} nextDisabled={(inbox.data?.items.length ?? 0) <= NOTIFICATION_PAGE_SIZE} />
    </>}
    </TabPanel>
    </Tabs>
  </Page>;
}

function PreferencesForm({ initial }: { initial: NotificationPreferences }) {
  const queryClient = useQueryClient();
  const { register, watch, setValue, handleSubmit, reset, setError, formState: { errors, isDirty, isSubmitting } } = useForm<NotificationSettingsValues>({ resolver: zodResolver(NotificationSettingsSchema), defaultValues: notificationSettingsValues(initial) });
  const blocker = useBlocker({ shouldBlockFn: () => isDirty, enableBeforeUnload: () => isDirty, withResolver: true });
  return <form className="notification-preferences rd-form" noValidate onSubmit={handleSubmit(async (values) => {
    try {
      const saved = await saveNotificationPreferences(values, initial);
      queryClient.setQueryData(notificationKeys.preferences, saved);
      reset(notificationSettingsValues(saved)); showToast('Notification preferences saved.');
    } catch (err) { applyServerErrors(err, setError, ['email_enabled', 'token_expiring', 'drafts_digest', 'quiet_enabled', 'start', 'end', 'time_zone']); }
  })}>
    <FormAlert errors={errors} />
    <fieldset className="notification-fields" disabled={isSubmitting}>
      <legend>Email delivery</legend>
      <Switch checked={watch('email_enabled')} onCheckedChange={(value) => setValue('email_enabled', value, { shouldDirty: true })}>Email notifications</Switch>
      <p className="ui-help">In-app notifications remain available when email is off.</p>
      <Switch checked={watch('token_expiring')} onCheckedChange={(value) => setValue('token_expiring', value, { shouldDirty: true })}>API token expiry reminders</Switch>
      <Switch checked={watch('drafts_digest')} onCheckedChange={(value) => setValue('drafts_digest', value, { shouldDirty: true })}>Daily list of drafts left by agents</Switch>
      <p className="ui-help">Every day at 08:00 in the site’s time zone, the drafts that agents left since the last mail and that you may review. No mail goes out when there are none.</p>
      <Switch checked={watch('quiet_enabled')} onCheckedChange={(value) => setValue('quiet_enabled', value, { shouldDirty: true })}>Quiet hours</Switch>
      <p className="ui-help">Email waits until quiet hours end. A window can run overnight. If someone signs in to your account after several failed tries, that email is always sent, even during quiet hours or when email is off.</p>
      {watch('quiet_enabled') && <div className="notification-quiet">
        <Field label="Start time" error={errors.start?.message}><Input type="time" {...register('start')} /></Field>
        <Field label="End time" error={errors.end?.message}><Input type="time" {...register('end')} /></Field>
        <Field label="Quiet-hours time zone" error={errors.time_zone?.message}><Input {...register('time_zone')} /></Field>
      </div>}
    </fieldset>
    <div><Button type="submit" variant="primary" busy={isSubmitting} disabled={!isDirty}>{isSubmitting ? 'Saving…' : 'Save preferences'}</Button></div>
    <Dialog open={blocker.status === 'blocked'} onOpenChange={(open) => { if (!open && blocker.status === 'blocked') blocker.reset(); }} role="alertdialog" title="Leave without saving?" description="Your notification preferences have not been saved." footer={<><Button onClick={() => blocker.status === 'blocked' && blocker.reset()}>Stay</Button><Button onClick={() => blocker.status === 'blocked' && blocker.proceed()}>Leave without saving</Button></>} />
  </form>;
}

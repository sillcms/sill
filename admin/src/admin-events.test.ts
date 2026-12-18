/// <reference types="bun" />
import { expect, spyOn, test } from 'bun:test';
import { QueryClient } from '@tanstack/react-query';
import { type AdminEvent, adminEventsLive, attachAdminEvents, onAdminEvent } from './admin-events';
import { deployKeys } from './deploys';
import { entryKeys } from './entries';
import { homeKeys } from './home';
import { shellKeys } from './nav';
import { notificationKeys } from './notifications';
import { toolKeys } from './tools';
import { translationKeys } from './translations';

type Handler = (event: MessageEvent) => void;

function fakeSource() {
  const handlers = new Map<string, Handler[]>();
  return {
    handlers,
    add: (type: string, handler: Handler) => {
      const list = handlers.get(type) ?? [];
      list.push(handler);
      handlers.set(type, list);
    },
    emit: (type: string, event?: AdminEvent) => {
      const message = new MessageEvent(type, { data: event ? JSON.stringify(event) : '' });
      for (const handler of handlers.get(type) ?? []) handler(message);
    },
  };
}

function setup() {
  const queryClient = new QueryClient();
  const invalidate = spyOn(queryClient, 'invalidateQueries');
  const source = fakeSource();
  const detach = attachAdminEvents(source.add, queryClient);
  const keys = () => invalidate.mock.calls.map((call) => call[0]?.queryKey);
  return { source, detach, keys };
}

test('entry.changed invalidates lists, sidebar counts, home and the entry detail', () => {
  const { source, detach, keys } = setup();
  source.emit('entry.changed', { type: 'entry.changed', entry_id: 'e1', version: 4 });
  expect(keys()).toEqual([
    entryKeys.lists(),
    shellKeys.countsAll(),
    homeKeys.all,
    entryKeys.groups(),
    translationKeys.all,
    entryKeys.detail('e1'),
  ]);
  detach();
});

test('entry.changed without an entry id skips the detail refetch', () => {
  const { source, detach, keys } = setup();
  source.emit('entry.changed', { type: 'entry.changed' });
  expect(keys()).toEqual([entryKeys.lists(), shellKeys.countsAll(), homeKeys.all, entryKeys.groups(), translationKeys.all]);
  detach();
});

test('review.changed invalidates lists, home and the entry detail', () => {
  const { source, detach, keys } = setup();
  source.emit('review.changed', { type: 'review.changed', entry_id: 'e2' });
  expect(keys()).toEqual([entryKeys.lists(), homeKeys.all, entryKeys.detail('e2')]);
  detach();
});

test('notification invalidates the notification queries', () => {
  const { source, detach, keys } = setup();
  source.emit('notification', { type: 'notification' });
  expect(keys()).toEqual([notificationKeys.all]);
  detach();
});

test('job.changed invalidates tool queries, and deploy also the live state and the publishing history', () => {
  const { source, detach, keys } = setup();
  source.emit('job.changed', { type: 'job.changed', kind: 'import', job_id: 'j1', status: 'running' });
  expect(keys()).toEqual([toolKeys.all]);
  source.emit('job.changed', { type: 'job.changed', kind: 'deploy', job_id: 'j2', status: 'done' });
  expect(keys()).toEqual([toolKeys.all, toolKeys.all, homeKeys.live(), deployKeys.all]);
  detach();
});

test('events reach onAdminEvent subscribers with the parsed payload', () => {
  const { source, detach } = setup();
  const seen: AdminEvent[] = [];
  const off = onAdminEvent((event) => seen.push(event));
  source.emit('entry.changed', { type: 'entry.changed', entry_id: 'e1', actor_id: 'u1', version: 2 });
  expect(seen).toEqual([{ type: 'entry.changed', entry_id: 'e1', actor_id: 'u1', version: 2 }]);
  off();
  source.emit('entry.changed', { type: 'entry.changed', entry_id: 'e1' });
  expect(seen).toHaveLength(1);
  detach();
});

test('the live flag follows connected and error events', () => {
  const { source, detach } = setup();
  expect(adminEventsLive()).toBe(false);
  source.emit('connected');
  expect(adminEventsLive()).toBe(true);
  source.emit('error');
  expect(adminEventsLive()).toBe(false);
  source.emit('connected');
  expect(adminEventsLive()).toBe(true);
  detach();
  expect(adminEventsLive()).toBe(false);
});

const reconcileKeys = [
  notificationKeys.all,
  entryKeys.all,
  shellKeys.countsAll(),
  homeKeys.all,
  toolKeys.all,
  translationKeys.all,
  deployKeys.all,
];

test('only a reconnect reconciles missed updates', () => {
  const { source, detach, keys } = setup();
  source.emit('connected');
  expect(keys()).toEqual([]);
  source.emit('error');
  source.emit('connected');
  expect(keys()).toEqual(reconcileKeys);
  detach();
});

test('a reconnect after a rotate event does not reconcile', () => {
  const { source, detach, keys } = setup();
  source.emit('connected');
  source.emit('rotate');
  source.emit('error');
  source.emit('connected');
  expect(keys()).toEqual([]);
  // The next close has no rotate, so its reconnect reconciles.
  source.emit('error');
  source.emit('connected');
  expect(keys()).toEqual(reconcileKeys);
  detach();
});

test('a failed reconnect after a rotate still reconciles', () => {
  const { source, detach, keys } = setup();
  source.emit('connected');
  source.emit('rotate');
  source.emit('error');
  source.emit('error');
  source.emit('connected');
  expect(keys()).toEqual(reconcileKeys);
  detach();
});

test('an unparseable message is dropped', () => {
  const { source, detach, keys } = setup();
  const message = new MessageEvent('entry.changed', { data: 'not json' });
  for (const handler of source.handlers.get('entry.changed') ?? []) handler(message);
  expect(keys()).toEqual([]);
  detach();
});

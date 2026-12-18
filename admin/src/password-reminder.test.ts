/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { expect, test } from 'bun:test';
import type { Profile } from './api';
import { dismissPasswordReminder, mountPasswordReminder, passwordReminder, passwordReminderId } from './password-reminder';

function memoryStorage() {
  const items = new Map<string, string>();
  return {
    getItem: (key: string) => items.get(key) ?? null,
    setItem: (key: string, value: string) => void items.set(key, value),
  };
}

function profile(due: boolean, ageDays: number | null, id = 'u1'): Profile {
  return {
    id,
    email: 'ada@example.test',
    name: 'Ada',
    role: 'editor',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    display_name: '',
    time_zone: '',
    theme: 'system',
    avatar_media_id: null,
    avatar_url: null,
    email_managed_by: null,
    password_change_due: due,
    password_age_days: ageDays,
    can_publish: true,
    capabilities: capabilitiesFor('editor'),
    edits_own_published: editsOwnPublished('editor'),
  };
}

test('shows the age when the password is due', () => {
  expect(passwordReminder(profile(true, 91), memoryStorage())).toBe('Your password is 91 days old. Change it?');
});

test('stays hidden when the password is not due', () => {
  expect(passwordReminder(profile(false, null), memoryStorage())).toBeNull();
});

test('Later hides it for the rest of the session, for that user only', () => {
  const storage = memoryStorage();
  dismissPasswordReminder('u1', storage);
  expect(passwordReminder(profile(true, 91), storage)).toBeNull();
  expect(passwordReminder(profile(true, 91, 'u2'), storage)).toBe('Your password is 91 days old. Change it?');
});

function fakeToasts() {
  const open = new Map<string, () => void>();
  return {
    open,
    show: (_message: string, _onLater: () => void, onClose: () => void) => void open.set(passwordReminderId, onClose),
    close: (id: string) => {
      const onClose = open.get(id);
      open.delete(id);
      onClose?.();
    },
  };
}

test('signing out closes the reminder without counting it as Later', () => {
  const storage = memoryStorage();
  const toasts = fakeToasts();
  const unmount = mountPasswordReminder(profile(true, 91), storage, toasts);
  expect(toasts.open.has(passwordReminderId)).toBe(true);
  unmount();
  expect(toasts.open.has(passwordReminderId)).toBe(false);
  expect(passwordReminder(profile(true, 91), storage)).toBe('Your password is 91 days old. Change it?');
});

test('closing the reminder by hand counts as Later', () => {
  const storage = memoryStorage();
  const toasts = fakeToasts();
  mountPasswordReminder(profile(true, 91), storage, toasts);
  toasts.close(passwordReminderId);
  expect(passwordReminder(profile(true, 91), storage)).toBeNull();
});

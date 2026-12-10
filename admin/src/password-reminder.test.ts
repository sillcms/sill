/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { Profile } from './api';
import { dismissPasswordReminder, passwordReminder } from './password-reminder';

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

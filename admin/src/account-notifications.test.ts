import { expect, test } from 'bun:test';
import { ProfileSchema } from './account';
import { NotificationSettingsSchema, notificationSettingsInput, notificationSettingsValues } from './notifications';

test('profile edits trim names and cannot overwrite appearance or email', () => {
  expect(ProfileSchema.parse({ name: '  Sam  ', display_name: '  Editor  ', time_zone: 'UTC', theme: 'dark', email: 'other@example.test' })).toEqual({ name: 'Sam', display_name: 'Editor', time_zone: 'UTC' });
  expect(ProfileSchema.safeParse({ name: '   ', display_name: '', time_zone: '' }).success).toBe(false);
});

test('quiet hours can cross midnight but cannot have equal endpoints or invalid times', () => {
  const values = { email_enabled: true, token_expiring: false, drafts_digest: false, quiet_enabled: true, start: '22:00', end: '06:00', time_zone: 'UTC' };
  expect(NotificationSettingsSchema.safeParse(values).success).toBe(true);
  expect(NotificationSettingsSchema.safeParse({ ...values, end: '22:00' }).success).toBe(false);
  expect(NotificationSettingsSchema.safeParse({ ...values, start: '25:00' }).success).toBe(false);
});

test('saving email delivery keeps token reminders disabled and clears disabled quiet hours', () => {
  const previous = { email_enabled: true, events: { 'token.expiring': false }, quiet_hours: { start: '22:00', end: '06:00', time_zone: 'UTC' } };
  const values = notificationSettingsValues(previous);
  expect(notificationSettingsInput({ ...values, email_enabled: false, quiet_enabled: false }, previous)).toEqual({ email_enabled: false, events: { 'token.expiring': false, 'drafts.digest': false }, quiet_hours: null });
});

test('the daily drafts mail is off until someone turns it on, and another save keeps the choice', () => {
  const unsaved = { email_enabled: true, events: { 'token.expiring': true }, quiet_hours: null };
  expect(notificationSettingsValues(unsaved).drafts_digest).toBe(false);
  const on = notificationSettingsInput({ ...notificationSettingsValues(unsaved), drafts_digest: true }, unsaved);
  expect(on.events).toEqual({ 'token.expiring': true, 'drafts.digest': true });
  expect(notificationSettingsInput({ ...notificationSettingsValues(on), token_expiring: false }, on).events).toEqual({ 'token.expiring': false, 'drafts.digest': true });
});

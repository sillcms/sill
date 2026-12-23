/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { Profile } from './api';
import { canViewAs, type Impersonation } from './impersonation';
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';

function me(role: 'administrator' | 'editor', impersonation: Impersonation | null = null): Profile {
  return {
    id: 'me',
    email: 'me@example.test',
    name: 'Me',
    role,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    display_name: '',
    time_zone: '',
    theme: 'system',
    avatar_media_id: null,
    avatar_url: null,
    email_managed_by: null,
    password_change_due: false,
    password_age_days: null,
    can_publish: true,
    capabilities: capabilitiesFor(role),
    edits_own_published: editsOwnPublished(role),
    impersonation,
  };
}

const editor = { id: 'ed', role: 'editor', deactivated_at: null };

test('only an administrator sees View as, and only for an active user who is not an administrator', () => {
  expect(canViewAs(me('administrator'), editor)).toBe(true);
  expect(canViewAs(me('editor'), { ...editor, id: 'other' })).toBe(false);
  expect(canViewAs(me('administrator'), { ...editor, id: 'me' })).toBe(false);
  expect(canViewAs(me('administrator'), { ...editor, role: 'administrator' })).toBe(false);
  expect(canViewAs(me('administrator'), { ...editor, deactivated_at: '2026-01-02T00:00:00Z' })).toBe(false);
});

test('View as is hidden while already viewing as someone', () => {
  const active: Impersonation = {
    id: 'i',
    administrator_id: 'a',
    administrator_name: 'A',
    target_id: 'me',
    target_name: 'Me',
    reason: 'r',
    started_at: '2026-01-01T00:00:00Z',
    expires_at: '2026-01-01T00:30:00Z',
    ended_at: null,
    end_cause: '',
    active: true,
  };
  expect(canViewAs(me('administrator', active), editor)).toBe(false);
});

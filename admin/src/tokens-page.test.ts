/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { expect, spyOn, test } from 'bun:test';
import { QueryClient } from '@tanstack/react-query';
import { type Profile, sessionQuery } from './api';
import { tokensLoader } from './routes/_app/tokens';
import { allTokensQuery, myTokensQuery } from './users';

function profile(role: Profile['role']): Profile {
  return {
    id: 'u1',
    email: 'a@example.com',
    name: 'Person',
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
  };
}

function loadedKeys(role: Profile['role']) {
  const queryClient = new QueryClient();
  queryClient.setQueryData(sessionQuery.queryKey, profile(role));
  const query = spyOn(queryClient, 'query').mockResolvedValue(undefined);
  tokensLoader({ context: { queryClient }, deps: { page: 1 } });
  return query.mock.calls.map((call) => call[0].queryKey);
}

test('the tokens loader fetches everyone’s tokens only for a role that can manage them', () => {
  expect(loadedKeys('editor')).toEqual([myTokensQuery.queryKey]);
  expect(loadedKeys('administrator')).toEqual([myTokensQuery.queryKey, allTokensQuery(1).queryKey]);
});

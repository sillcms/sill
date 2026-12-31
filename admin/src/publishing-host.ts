import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';

export type PublishingHostStatus = components['schemas']['PublishingHostStatus'];
export type PublishingHostConnection = components['schemas']['PublishingHostConnection'];
export type PublishingHostEnvironment = components['schemas']['PublishingHostEnvironment'];
export type PublishingHostProject = components['schemas']['PublishingHostProject'];
export type PublishingHostTestResult = components['schemas']['PublishingHostTestResult'];

export const publishingHosts = [
  {
    kind: 'cloudflare', name: 'Cloudflare Pages', keyHost: 'Cloudflare',
    line: 'Serves the site from Cloudflare’s network. The key can be limited to Pages.',
    accountId: true, project: 'project', projectLabel: 'Project', projectValue: 'name',
    keyPage: 'https://dash.cloudflare.com/profile/api-tokens',
    steps: [
      'Choose Create Token, then Create Custom Token.',
      'Under Permissions pick Account, Cloudflare Pages, Edit. Add nothing else.',
      'Under Account Resources pick only your account, then create the token and copy it.',
    ],
    keyNote: 'Create a Direct Upload project at Cloudflare first. Such a project cannot be switched to Git later.',
    guide: 'https://developers.cloudflare.com/pages/get-started/direct-upload/',
    guideLabel: "Cloudflare's Direct Upload guide",
    accepted: 'Cloudflare accepted the key. Choose the project.',
    empty: 'This account has no Pages project yet. Create one at Cloudflare, then check again.',
  },
  {
    kind: 'netlify', name: 'Netlify', keyHost: 'Netlify',
    line: "Serves the site from Netlify's network. The key covers the whole Netlify account.",
    accountId: false, project: 'site', projectLabel: 'Site', projectValue: 'id',
    keyPage: 'https://app.netlify.com/user/applications',
    steps: [
      'Open User settings, Applications, Personal access tokens.',
      'Choose New access token.',
      'Give it a name and an expiry date, then copy it.',
      'When your team signs in through SSO, allow the token for that team.',
    ],
    keyNote: 'The key reaches everything in that Netlify account. Netlify offers no narrower one.',
    guide: 'https://docs.sillcms.com/guides/publish-to-netlify/',
    guideLabel: 'Publish to Netlify guide',
    accepted: 'Netlify accepted the key. Choose the site.',
    empty: 'This account has no site yet. Create an empty one at Netlify, then check again.',
  },
] satisfies { kind: string; name: string; keyHost: string; line: string; accountId: boolean; project: string; projectLabel: string; projectValue: 'name' | 'id'; keyPage: string; steps: string[]; keyNote: string; guide: string; guideLabel: string; accepted: string; empty: string }[];

export type PublishingHost = typeof publishingHosts[number];

export function publishingHost(kind: string, label: string) {
  return publishingHosts.find((host) => host.kind === kind) ?? {
    name: label, projectLabel: 'Project', keyNote: 'Create a replacement key at the connected host.',
    guide: '', guideLabel: '',
  };
}


export const PAGES_TOKEN_REFUSED = 'Cloudflare refused the API token; check the token, its Cloudflare Pages permission and the account ID.';
export const PAGES_TOO_LARGE = 'The site is too large for Cloudflare Pages.';
export const PAGES_NOT_SIGNED_IN = 'The Cloudflare Pages upload is not signed in.';
export const PAGES_PROJECT_MISSING = 'The Cloudflare Pages project does not exist; create it with `wrangler pages project create`, then connect it again if it was connected in the admin.';
export const PAGES_PROJECT_REPLACED = 'The Cloudflare Pages project was replaced and has to be connected again.';
export const PAGES_TIMED_OUT = 'The Cloudflare Pages upload took longer than the upload timeout.';
export const PAGES_FAILED = 'The Cloudflare Pages upload failed; the server log has the details.';

export function isCloudflarePagesFailure(reason: string): boolean {
  return [PAGES_TOKEN_REFUSED, PAGES_TOO_LARGE, PAGES_NOT_SIGNED_IN, PAGES_PROJECT_MISSING, PAGES_PROJECT_REPLACED, PAGES_TIMED_OUT, PAGES_FAILED].includes(reason);
}

// The failure a connection's card explains: its newest upload outcome, while
// publishing through it is on.
export function connectionFailure(connection: PublishingHostConnection): string | null {
  if (connection.restored || !connection.enabled || !connection.last_failed_at) return null;
  if (connection.last_published_at && Date.parse(connection.last_published_at) >= Date.parse(connection.last_failed_at)) return null;
  return connection.last_failure_reason;
}

export const publishingHostKeys = {
  all: ['publishing-host'] as const,
  status: () => [...publishingHostKeys.all, 'status'] as const,
};

export const publishingHostStatusQuery = queryOptions({
  queryKey: publishingHostKeys.status(),
  queryFn: async ({ signal }) => (await api<{ data: PublishingHostStatus }>('/integrations/publishing', { signal })).data,
});

export function testPublishingHostKey(input: { kind: string; key: string; account_id?: string }, fetcher?: Fetcher) {
  return api<{ data: PublishingHostTestResult }>(
    '/integrations/publishing/test',
    { method: 'POST', body: JSON.stringify(input) },
    fetcher,
  ).then((r) => r.data);
}

export function connectPublishingHost(input: { kind: string; key: string; account_id?: string; project: string }, fetcher?: Fetcher) {
  return api<{ data: PublishingHostConnection }>(
    '/integrations/publishing/connection',
    { method: 'PUT', body: JSON.stringify(input) },
    fetcher,
  ).then((r) => r.data);
}

function ifMatch(version: string) {
  return { 'If-Match': `"${version}"` };
}

export function updatePublishingHostSettings(input: { auto_publish: boolean; enabled: boolean }, version: string, fetcher?: Fetcher) {
  return api<{ data: PublishingHostConnection }>(
    '/integrations/publishing/connection/settings',
    { method: 'PUT', body: JSON.stringify(input), headers: ifMatch(version) },
    fetcher,
  ).then((r) => r.data);
}

export function disconnectPublishingHost(version: string, fetcher?: Fetcher) {
  return api<void>('/integrations/publishing/connection', { method: 'DELETE', headers: ifMatch(version) }, fetcher);
}

export function replacePublishingHostKey(key: string, version: string, fetcher?: Fetcher) {
  return api<void>(
    '/integrations/publishing/connection/replace-key',
    { method: 'POST', body: JSON.stringify({ key }), headers: ifMatch(version) },
    fetcher,
  );
}

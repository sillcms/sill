import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';

export type PublishingHostStatus = components['schemas']['PublishingHostStatus'];
export type PublishingHostConnection = components['schemas']['PublishingHostConnection'];
export type PublishingHostEnvironment = components['schemas']['PublishingHostEnvironment'];
export type PublishingHostProject = components['schemas']['PublishingHostProject'];
export type PublishingHostTestResult = components['schemas']['PublishingHostTestResult'];

export const PAGES_TOKEN_REFUSED = 'Cloudflare refused the API token; check the token, its Cloudflare Pages permission and the account ID.';
export const PAGES_TOO_LARGE = 'The site is too large for Cloudflare Pages.';
export const PAGES_NOT_SIGNED_IN = 'The Cloudflare Pages upload is not signed in.';
export const PAGES_PROJECT_MISSING = 'The Cloudflare Pages project does not exist; create it with `wrangler pages project create`, then connect it again if it was connected in the admin.';
export const PAGES_PROJECT_REPLACED = 'The Cloudflare Pages project was replaced and has to be connected again.';
export const PAGES_TIMED_OUT = 'The Cloudflare Pages upload took longer than the upload timeout.';
export const PAGES_FAILED = 'The Cloudflare Pages upload failed; the server log has the details.';

export const ReasonNetlifyKeyRefused = 'Netlify refused the API key.';
export const ReasonNetlifySiteMissing = 'The Netlify site does not exist.';
export const ReasonNetlifyLocked = 'Publishing is locked at Netlify; the ready deploy is not the published deploy.';
export const ReasonNetlifyGitOnly = 'The Netlify site prevents production deploys through the API.';
export const ReasonNetlifyRateLimited = 'Netlify allows no more deploys for now; Sill will try again later.';
export const ReasonNetlifyTimedOut = 'The Netlify upload timed out.';
export const ReasonNetlifyFailed = 'The Netlify upload failed.';

type HostFailure = { text: string; replaceKey?: boolean; hideLastGood?: boolean };
type HostDescription = {
  kind: string;
  name: string;
  keyHost: string;
  line: string;
  accountId: boolean;
  accountHelp: string;
  project: string;
  projectLabel: string;
  projectValue: 'name' | 'id';
  keyPage: string;
  steps: string[];
  keyNote: string;
  replaceNote: string;
  guide: string;
  guideLabel: string;
  accepted: string;
  empty: string;
  failures: Record<string, HostFailure>;
};

export const publishingHosts: HostDescription[] = [
  {
    kind: 'cloudflare', name: 'Cloudflare Pages', keyHost: 'Cloudflare',
    line: 'Serves the site from Cloudflare’s network. The key can be limited to Pages.',
    accountId: true, project: 'project', projectLabel: 'Project', projectValue: 'name',
    accountHelp: "Copy it from the Cloudflare dashboard's address bar.",
    keyPage: 'https://dash.cloudflare.com/profile/api-tokens',
    steps: [
      'Choose Create Token, then Create Custom Token.',
      'Under Permissions pick Account, Cloudflare Pages, Edit. Add nothing else.',
      'Under Account Resources pick only your account, then create the token and copy it.',
    ],
    keyNote: 'Create a Direct Upload project at Cloudflare first. Such a project cannot be switched to Git later.',
    replaceNote: 'Create a new key with the same permission: Account, Cloudflare Pages, Edit.',
    guide: 'https://developers.cloudflare.com/pages/get-started/direct-upload/',
    guideLabel: "Cloudflare's Direct Upload guide",
    accepted: 'Cloudflare accepted the key. Choose the project.',
    empty: 'This account has no Pages project yet. Create one at Cloudflare, then check again.',
    failures: {
      [PAGES_TOKEN_REFUSED]: { text: 'Cloudflare Pages refused the key, so nothing was uploaded. It may have expired or been deleted. Replace the key, then publish again.', replaceKey: true },
      [PAGES_TOO_LARGE]: { text: 'The site is too large for Cloudflare Pages, which takes at most 20,000 files of up to 25 MiB each. Make the site smaller, then publish again. For another host, create the files under Host it yourself.' },
      [PAGES_PROJECT_MISSING]: { text: 'The Cloudflare Pages project no longer exists. Create it at Cloudflare, then disconnect and connect again, or disconnect and connect another one.', hideLastGood: true },
      [PAGES_PROJECT_REPLACED]: { text: 'The project at Cloudflare is not the one that was connected. Disconnect, then connect again.', hideLastGood: true },
      [PAGES_TIMED_OUT]: { text: 'The upload to Cloudflare Pages took too long, so nothing was uploaded. Publish again. If it keeps happening, check the server’s connection to Cloudflare.' },
      [PAGES_NOT_SIGNED_IN]: { text: 'Cloudflare Pages was not signed in, so nothing was uploaded. Replace the key, then publish again.' },
      [PAGES_FAILED]: { text: 'The upload to Cloudflare Pages failed, so nothing was uploaded. Publish again. The server log has the details.' },
    },
  },
  {
    kind: 'netlify', name: 'Netlify', keyHost: 'Netlify',
    line: "Serves the site from Netlify's network. The key reaches every Netlify team you belong to, except teams that require single sign-on and that you did not allow.",
    accountId: false, project: 'site', projectLabel: 'Site', projectValue: 'id',
    accountHelp: '',
    keyPage: 'https://app.netlify.com/user/applications',
    steps: [
      'Open User settings, Applications, Personal access tokens.',
      'Choose New access token.',
      'Give it a name and an expiry date, then copy it.',
      'If a team requires single sign-on, allow the token for that team.',
    ],
    keyNote: 'The key acts as you: it reaches everything in every team you belong to, except teams that require single sign-on and that you did not allow. Netlify offers no narrower one.',
    replaceNote: 'Create a new key from the same Netlify account. It reaches everything in every team you belong to, except teams that require single sign-on and that you did not allow.',
    guide: 'https://github.com/sillcms/sill/blob/main/docs/guides/publish-to-netlify.md',
    guideLabel: 'Publish to Netlify guide',
    accepted: 'Netlify accepted the key. Choose the site.',
    empty: 'This account has no site yet. Create an empty one at Netlify, then check again.',
    failures: {
      [ReasonNetlifyKeyRefused]: { text: 'Netlify refused the key. It may have expired or been deleted. Replace the key, then publish again.', replaceKey: true },
      [ReasonNetlifySiteMissing]: { text: 'The Netlify site no longer exists. Create a site at Netlify, then disconnect and connect again.', hideLastGood: true },
      [ReasonNetlifyLocked]: { text: 'Publishing is locked at Netlify. Unlock publishing at Netlify, then use Publish now.' },
      [ReasonNetlifyGitOnly]: { text: 'The Netlify site only allows Git production deploys. Allow production deploys through the API at Netlify, then use Publish now.' },
      [ReasonNetlifyRateLimited]: { text: 'Netlify allows no more deploys for now. Sill tries again by itself. Publish now works too.' },
      [ReasonNetlifyTimedOut]: { text: 'The upload to Netlify took too long. Publish again. If it keeps happening, check the server’s connection to Netlify.' },
      [ReasonNetlifyFailed]: { text: 'The upload to Netlify failed. Publish again. The server log has the details.' },
    },
  },
];

export type PublishingHost = typeof publishingHosts[number];

export function publishingHost(kind: string, label: string) {
  const failures: Record<string, HostFailure> = {};
  return publishingHosts.find((host) => host.kind === kind) ?? {
    failures, name: label, projectLabel: 'Project', replaceNote: 'Create a replacement key at the connected host.',
    keyHost: label, keyPage: '',
  };
}

export function isPublishingHostFailure(kind: string, reason: string): boolean {
  return Boolean(publishingHosts.find((host) => host.kind === kind)?.failures[reason]);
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

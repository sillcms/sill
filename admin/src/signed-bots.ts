import { queryOptions } from '@tanstack/react-query';
import type { operations } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type SignedBot = operations['listSignedBots']['responses'][200]['content']['application/json']['data'][number];
export type Treatment = SignedBot['last_treatment'];

export const signedBotsQuery = queryOptions({
  queryKey: ['agents', 'signed-bots'],
  queryFn: async ({ signal }) => (await api<{ data: SignedBot[] }>('/signed-bots', { signal })).data,
  staleTime: 30_000,
});

export const treatmentLabels: Record<Treatment, string> = {
  served: 'Served',
  rate_limited: 'Rate limited',
  refused: 'Refused',
  error: 'Error',
};

// The name is what the bot declared: the host of its key directory and the key
// id it signed with. A valid signature proves the key, not who owns the host.
export const botName = (bot: Pick<SignedBot, 'agent' | 'key_id'>) => bot.agent || 'No directory';

export const webBotAuthSources = [
  { label: 'Web Bot Auth draft', url: 'https://datatracker.ietf.org/doc/draft-meunier-web-bot-auth-architecture/' },
  { label: 'HTTP Message Signatures', url: 'https://www.rfc-editor.org/rfc/rfc9421' },
  { label: 'Source', url: 'https://github.com/sillcms/sill/blob/main/api/internal/botauth/verify.go' },
];

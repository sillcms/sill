import { z } from 'zod';
import { api, type Fetcher, type Profile } from './api';

export const ProfileSchema = z.object({
  name: z.string().trim().min(1, 'Enter your name.').max(200),
  display_name: z.string().trim().max(200),
  time_zone: z.string().trim(),
});
export type ProfileValues = z.infer<typeof ProfileSchema>;

export function profileValues(profile: Profile): ProfileValues {
  return { name: profile.name, display_name: profile.display_name, time_zone: profile.time_zone };
}

export async function saveProfile(values: ProfileValues, fetcher?: Fetcher): Promise<Profile> {
  return (await api<{ data: Profile }>('/session', { method: 'PATCH', body: JSON.stringify(ProfileSchema.parse(values)) }, fetcher)).data;
}

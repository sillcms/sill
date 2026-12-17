import { api, type Profile } from './api';

export function updateTheme(theme: Profile['theme']) {
  return api<{ data: Profile }>('/session', {
    method: 'PATCH',
    body: JSON.stringify({ theme }),
  }).then((result) => result.data);
}

export function applyTheme(theme: Profile['theme'], root: Pick<HTMLElement, 'dataset'>) {
  if (theme === 'system') delete root.dataset.theme;
  else root.dataset.theme = theme;
}

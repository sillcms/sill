import { createContext, useContext } from 'react';
import type { AdminSite } from '../nav';

// The `lang` and `dir` of an entry's own text. They go on each text control,
// never around the admin, whose labels keep their own language and direction.
// Outside an entry both are absent.
export type EntryText = { lang?: string; dir?: 'ltr' | 'rtl' | undefined };

export const EntryTextContext = createContext<EntryText>({});
export const useEntryText = () => useContext(EntryTextContext);

export function entryText(code: string, site: AdminSite | undefined): EntryText {
  return { lang: code, dir: site?.languages.find((language) => language.code === code)?.direction };
}

// The admin's own, for a card that sits inside the body's text.
export const ADMIN_TEXT = { lang: 'en', dir: 'ltr' } as const;

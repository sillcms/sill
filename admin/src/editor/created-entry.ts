import { useRouter } from '@tanstack/react-router';
import { useEffect, useRef } from 'react';
import type { Entry } from '../entries';
import { closeToast, showToast } from '../toast';

type Place = { pathname: string; search: object };

const typeIn = (search: object) => ('type' in search ? search.type : undefined);
const viewIn = (search: object) => ('view' in search ? search.view : undefined);

// Another type in the address is another page: a new-entry form is mounted per
// type. So is another saved view, which decides the type of the entries list.
export const samePage = (a: Place, b: Place) =>
  a.pathname === b.pathname && typeIn(a.search) === typeIn(b.search) && viewIn(a.search) === viewIn(b.search);

// Where a person is when the answer to a create request comes. `here` is read
// when the request starts. Someone who went elsewhere since, or whose next page
// is loading, is not moved to the entry, which could drop what they type there:
// `offer` names it in a toast that opens it.
export function useCreatedEntry() {
  const router = useRouter();
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  return {
    here: (): Place => router.latestLocation,
    stillAt: (from: Place) => mounted.current && samePage(router.latestLocation, from),
    offer: (entry: Entry) => {
      const id = `created:${entry.id}`;
      const open = () => {
        closeToast(id);
        void router.navigate({ to: '/entries/$id', params: { id: entry.id } });
      };
      showToast(`Created “${entry.title}” as a draft.`, { label: 'Open', onClick: open }, { id });
    },
  };
}

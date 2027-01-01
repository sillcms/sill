import { hashKey, type Mutation, MutationCache, type Query, QueryCache, QueryClient } from '@tanstack/react-query';
import { ApiError, errorText, sessionQuery } from './api';
import { isNetworkRefusal } from './network-block';
import { showToast } from './toast';

declare module '@tanstack/react-query' {
  interface Register {
    mutationMeta: {
      // false: the mutation shows its own error, as a form's role="alert" summary does.
      errorToast?: false;
      errorMessage?: string | ((error: Error) => string);
    };
  }
}

// onSignedOut runs when the session ends while the editor is signed in.
export function createQueryClient(onSignedOut: () => void = () => {}) {
  const queryClient: QueryClient = new QueryClient({
    queryCache: new QueryCache({ onError: onQueryError }),
    mutationCache: new MutationCache({ onError: onMutationError }),
    defaultOptions: {
      queries: {
        retry: (failureCount, error) => !(error instanceof ApiError && error.status < 500) && failureCount < 2,
      },
    },
  });

  function recheckSession(error: Error, query?: Query<unknown, unknown, unknown>) {
    // The session's own failure must not refetch it again: that loops. A 401
    // with a user still cached means the session ended under the shell; on the
    // first load there is no user and the guard redirects.
    if (query?.queryHash === hashKey(sessionQuery.queryKey)) {
      if (error instanceof ApiError && error.status === 401 && query.state.data !== undefined) onSignedOut();
      return;
    }
    // The network was refused, whoever asked: it says nothing about the session.
    if (!(error instanceof ApiError) || isNetworkRefusal(error.problem)) return;
    // user_changed: another tab signed someone else in, and the answer to the
    // session query is what tells this tab (see SessionWatch).
    if (error.status !== 401 && error.status !== 403 && error.problem.code !== 'user_changed') return;
    // A window focus refetches every query on screen and each 401 lands here:
    // join a session fetch already running instead of restarting it, and skip
    // a 401 once the session itself answered 401. After "Stay" on the unsaved
    // changes dialog, another query's 401 no longer asks.
    const session = queryClient.getQueryState(sessionQuery.queryKey);
    if (error.status === 401 && session?.error instanceof ApiError && session.error.status === 401) return;
    void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey, exact: true }, { cancelRefetch: false });
  }

  // A screen that swaps itself for an error message would unmount a form with
  // unsaved text while the sign-in dialog is open, so a 401 leaves an answer
  // already on screen as it is; signing in again refetches it. A 403 is
  // different: what the query read before may be closed to this person now,
  // and no later failure may bring it back.
  function onQueryError(error: Error, query: Query<unknown, unknown, unknown>) {
    recheckSession(error, query);
    if (query.queryHash === hashKey(sessionQuery.queryKey) || query.state.data === undefined) return;
    if (!(error instanceof ApiError)) return;
    // A refused network covers the page and ends when the person reconnects.
    const outside = isNetworkRefusal(error.problem);
    if (error.status === 403 && !outside) query.setState({ data: undefined, dataUpdatedAt: 0 });
    if (error.status === 401 || outside) query.setState({ status: 'success', error: null });
  }

  function onMutationError(error: Error, _variables: unknown, _result: unknown, mutation: Mutation<unknown, unknown, unknown>) {
    recheckSession(error);
    if (mutation.meta?.errorToast === false || error.name === 'AbortError') return;
    if (error instanceof ApiError && (error.status === 401 || error.proofCancelled || isNetworkRefusal(error.problem))) return;
    const message = mutation.meta?.errorMessage;
    showToast(typeof message === 'function' ? message(error) : (message ?? writeErrorText(error)));
  }

  return queryClient;
}

function writeErrorText(error: Error): string {
  return error instanceof ApiError && error.status >= 500 ? 'The server could not save the change. Try again.' : errorText(error);
}

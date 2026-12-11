import { hashKey, type Mutation, MutationCache, type Query, QueryCache, QueryClient } from '@tanstack/react-query';
import { ApiError, errorText, sessionQuery } from './api';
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
    queryCache: new QueryCache({ onError: recheckSession }),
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
    if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
      void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey, exact: true });
    }
  }

  function onMutationError(error: Error, _variables: unknown, _result: unknown, mutation: Mutation<unknown, unknown, unknown>) {
    recheckSession(error);
    if (mutation.meta?.errorToast === false || error.name === 'AbortError') return;
    if (error instanceof ApiError && error.status === 401) return;
    const message = mutation.meta?.errorMessage;
    showToast(typeof message === 'function' ? message(error) : (message ?? writeErrorText(error)));
  }

  return queryClient;
}

function writeErrorText(error: Error): string {
  return error instanceof ApiError && error.status >= 500 ? 'The server could not save the change. Try again.' : errorText(error);
}

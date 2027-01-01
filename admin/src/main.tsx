import { QueryClientProvider } from '@tanstack/react-query';
import { createRouter, RouterProvider } from '@tanstack/react-router';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { endExpiredSession } from './auth';
import { holdTabAtDialogEdge } from './focus-guard';
import { NetworkBlockedPage } from './NetworkBlockedPage';
import { createQueryClient } from './query-client';
import { RouteError } from './route-error';
import { routeTree } from './routeTree.gen';
import { installStaleChunkReload } from './stale-chunk';
import { Toasts } from './Toasts';
import './ui/fonts';
import './ui/tokens.css';
import './ui/ui.css';
import './styles.css';

installStaleChunkReload();
holdTabAtDialogEdge(document);

const queryClient = createQueryClient(() => endExpiredSession(router, queryClient));
const router = createRouter({
  routeTree,
  context: { queryClient },
  defaultErrorComponent: RouteError,
});

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router;
  }
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
      <NetworkBlockedPage router={router} />
      <Toasts />
    </QueryClientProvider>
  </StrictMode>,
);

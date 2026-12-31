import type { QueryClient } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';

export type PublishStatus = components['schemas']['PublishStatus'];

export const publishStateKeys = {
  all: ['publish-state'] as const,
};

export function invalidatePublishState(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: publishStateKeys.all });
}

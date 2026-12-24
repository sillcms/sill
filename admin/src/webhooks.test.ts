import { expect, test } from 'bun:test';
import { deliveryResult, WebhookSchema, WebhookSearch } from './webhooks';

const input = { name: '', url: 'https://example.test/hooks', events: ['entry.published'], languages: [] };

test('webhook URLs must be absolute HTTPS without embedded credentials', () => {
  expect(WebhookSchema.safeParse(input).success).toBe(true);
  for (const url of ['/relative', 'http://example.test/hooks', 'https://user:password@example.test/hooks', 'not a URL']) {
    expect(WebhookSchema.safeParse({ ...input, url }).success).toBe(false);
  }
});

test('webhooks cannot subscribe to no events or unsupported events', () => {
  expect(WebhookSchema.safeParse({ ...input, events: [] }).success).toBe(false);
  expect(WebhookSchema.safeParse({ ...input, events: ['entry.created'] }).success).toBe(false);
});

test('one bad filter in the address leaves the others', () => {
  expect(WebhookSearch.parse({ view: 'deliveries', result: 'lost', page: 2 })).toEqual({ view: 'deliveries', page: 2, result: undefined, endpoint: undefined, delivery: undefined });
});

test('a pending delivery is retrying only after its first attempt', () => {
  expect(deliveryResult({ status: 'pending', attempts: 0 }).label).toBe('Queued');
  expect(deliveryResult({ status: 'pending', attempts: 3 }).label).toBe('Retrying');
});

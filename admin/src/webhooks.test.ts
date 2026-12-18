import { expect, test } from 'bun:test';
import { WebhookSchema } from './webhooks';

const input = { url: 'https://example.test/hooks', events: ['entry.published'], secret: 'verification-only-signing-key' };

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

test('a webhook signing secret cannot be empty or too short', () => {
  expect(WebhookSchema.safeParse({ ...input, secret: '' }).success).toBe(false);
  expect(WebhookSchema.safeParse({ ...input, secret: 'short' }).success).toBe(false);
});

/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { ACTION_WORDS, KIND_WORDS } from './audit-actions';

test('every action the API records has plain words, and so has its object', async () => {
  const routes = await Bun.file(new URL('../../api/internal/httpapi/audit_routes.go', import.meta.url)).text();
  const recorded = [...routes.matchAll(/audited\("([^"]+)", "([^"]*)"/g)];
  expect(recorded.length).toBeGreaterThan(50);
  const missing = recorded.flatMap(([, action = '', kind = '']) => [
    ...(action in ACTION_WORDS ? [] : [action]),
    ...(kind === '' || kind in KIND_WORDS ? [] : [kind]),
  ]);
  expect(missing).toEqual([]);
});

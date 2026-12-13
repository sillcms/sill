/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import type { UseFormSetError } from 'react-hook-form';
import { ApiError } from './api';
import { applyServerErrors } from './form-errors';

type Form = { title: string; slug: string; body: string };
type Call = { name: string; message?: string | undefined; shouldFocus?: boolean | undefined };

function recorder() {
  const calls: Call[] = [];
  const setError: UseFormSetError<Form> = (name, error, options) => {
    calls.push({ name, message: error.message, shouldFocus: options?.shouldFocus });
  };
  return { calls, setError };
}

const fields = ['title', 'slug', 'body'] as const;

describe('applyServerErrors', () => {
  test('sets every field error and focuses the first in form order', () => {
    const { calls, setError } = recorder();
    const err = new ApiError(422, 'Fix the highlighted fields.', 'body', [
      { field: 'body', message: 'Body is too long.' },
      { field: 'slug', message: 'Slug is taken.' },
    ]);
    expect(applyServerErrors(err, setError, fields)).toBe(true);
    expect(calls).toEqual([
      { name: 'slug', message: 'Slug is taken.', shouldFocus: true },
      { name: 'body', message: 'Body is too long.', shouldFocus: false },
    ]);
  });

  test('joins several messages for one field', () => {
    const { calls, setError } = recorder();
    const err = new ApiError(422, 'x', 'slug', [
      { field: 'slug', message: 'Slug is taken.' },
      { field: 'slug', message: 'Slug is too long.' },
    ]);
    applyServerErrors(err, setError, fields);
    expect(calls).toEqual([{ name: 'slug', message: 'Slug is taken. Slug is too long.', shouldFocus: true }]);
  });

  test('a field the form does not have goes to root with the detail', () => {
    const { calls, setError } = recorder();
    const err = new ApiError(422, 'Language is not enabled.', 'lang', [
      { field: 'title', message: 'Title is required.' },
      { field: 'lang', message: 'Unknown language.' },
    ]);
    expect(applyServerErrors(err, setError, fields)).toBe(true);
    expect(calls).toEqual([
      { name: 'title', message: 'Title is required.', shouldFocus: true },
      { name: 'root.server', message: 'Language is not enabled.', shouldFocus: undefined },
    ]);
  });

  test('a problem without errors[] sets only root', () => {
    const { calls, setError } = recorder();
    expect(applyServerErrors(new ApiError(409, 'Someone else saved first.'), setError, fields)).toBe(false);
    expect(calls).toEqual([{ name: 'root.server', message: 'Someone else saved first.', shouldFocus: undefined }]);
  });

  test('a network failure sets a generic root message', () => {
    const { calls, setError } = recorder();
    expect(applyServerErrors(new TypeError('Failed to fetch'), setError, fields)).toBe(false);
    expect(calls).toEqual([{ name: 'root.server', message: 'Could not reach the server.', shouldFocus: undefined }]);
  });
});

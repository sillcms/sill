import { expect, test } from 'bun:test';
import { itemKindChoices } from './blocks';

test('an unknown stored item kind is a named other choice, not the raw value', () => {
  expect(itemKindChoices('star')).toContainEqual({ value: 'star', label: 'Other kind' });
  expect(itemKindChoices('star').map((choice) => choice.label)).not.toContain('star');
  expect(itemKindChoices('check').map((choice) => choice.value)).toEqual(['', 'check', 'caveat']);
});

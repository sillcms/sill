import { describe, expect, test } from 'bun:test';
import { parseDomains, ssoMessage, ssoStartURL } from './sso';

describe('sso', () => {
  test('parseDomains splits on lines, commas and spaces and drops blanks', () => {
    expect(parseDomains('example.com\n corp.example.com, ,other.test\n\n')).toEqual([
      'example.com',
      'corp.example.com',
      'other.test',
    ]);
  });

  test('ssoMessage explains known reasons and falls back for unknown ones', () => {
    expect(ssoMessage('not_invited')).toContain('Ask an administrator');
    expect(ssoMessage('not_linked')).toContain('not connected');
    expect(ssoMessage('invite_email_mismatch')).toContain('SSO email does not match the invite');
    expect(ssoMessage('<script>')).toBe(ssoMessage('failed'));
    expect(ssoMessage(undefined)).toBe('');
    expect(ssoMessage('two_factor')).toBe('');
    expect(ssoMessage('two_factor_passkey')).toBe('');
    expect(ssoMessage('__proto__')).toBe(ssoMessage('failed'));
    expect(ssoMessage('constructor')).toBe(ssoMessage('failed'));
    expect(ssoMessage('toString')).toBe(ssoMessage('failed'));
  });

  test('ssoStartURL carries the return path as a query parameter', () => {
    expect(ssoStartURL('/entries?type=post')).toBe(
      '/api/v1/admin/session/oidc/start?redirect=%2Fentries%3Ftype%3Dpost',
    );
  });
});

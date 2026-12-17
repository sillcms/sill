/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import {
  arrayBufferToBase64url,
  base64urlToArrayBuffer,
  creationOptionsFromJSON,
  qrPicture,
  revokeOAuthGrant,
  securityErrorText,
} from './account-security';
import { ApiError } from './api';
import { mustAt } from './test-utils';

function bytes(value: BufferSource): number[] {
  if (value instanceof ArrayBuffer) return Array.from(new Uint8Array(value));
  return Array.from(new Uint8Array(value.buffer, value.byteOffset, value.byteLength));
}

describe('base64url conversion', () => {
  test('round-trips binary values without padding', () => {
    const input = new Uint8Array([1, 2, 3, 255]).buffer;
    expect(arrayBufferToBase64url(input)).toBe('AQID_w');
    expect(bytes(base64urlToArrayBuffer('AQID_w'))).toEqual([1, 2, 3, 255]);
    expect(bytes(base64urlToArrayBuffer('BQ'))).toEqual([5]);
  });
});

describe('creationOptionsFromJSON', () => {
  test('turns the server JSON into WebAuthn binary options', () => {
    const options = creationOptionsFromJSON({
      publicKey: {
        challenge: 'AQID_w',
        rp: { id: 'admin.test', name: 'Sill' },
        user: { id: 'CQgH', name: 'a@example.com', displayName: 'Admin' },
        pubKeyCredParams: [
          { type: 'public-key', alg: -7 },
          { type: 'public-key', alg: -257 },
        ],
        timeout: 60_000,
        excludeCredentials: [{ type: 'public-key', id: 'BQ', transports: ['internal'] }],
        authenticatorSelection: {
          requireResidentKey: true,
          residentKey: 'required',
          userVerification: 'preferred',
        },
        attestation: 'none',
      },
    });

    expect(bytes(options.challenge)).toEqual([1, 2, 3, 255]);
    expect(options.rp).toEqual({ id: 'admin.test', name: 'Sill' });
    expect(bytes(options.user.id)).toEqual([9, 8, 7]);
    expect(options.user.name).toBe('a@example.com');
    expect(options.pubKeyCredParams).toEqual([
      { type: 'public-key', alg: -7 },
      { type: 'public-key', alg: -257 },
    ]);
    expect(options.timeout).toBe(60_000);
    const excluded = mustAt(options.excludeCredentials, 0);
    expect(bytes(excluded.id)).toEqual([5]);
    expect(excluded.transports).toEqual(['internal']);
    expect(options.authenticatorSelection).toEqual({
      requireResidentKey: true,
      residentKey: 'required',
      userVerification: 'preferred',
    });
    expect(options.attestation).toBe('none');
  });

  test('refuses incomplete server JSON instead of passing an empty challenge to the browser', () => {
    expect(() =>
      creationOptionsFromJSON({
        publicKey: {
          rp: { id: 'admin.test', name: 'Sill' },
          user: { id: 'CQgH', name: 'a@example.com', displayName: 'Admin' },
          pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
        },
      }),
    ).toThrow('incomplete passkey options');
  });
});

describe('qrPicture', () => {
  test('makes an SVG path with a quiet zone around the QR matrix', () => {
    const picture = qrPicture('otpauth://totp/Sill:a@example.com?secret=JBSWY3DPEHPK3PXP&issuer=Sill');
    expect(picture.size).toBe(45);
    expect(picture.path.startsWith('M4 4h1v1h-1z')).toBe(true);
    expect(picture.path.length).toBeGreaterThan(1_000);
  });
});

describe('securityErrorText', () => {
  test('uses the wording people understand for a wrong password or code', () => {
    expect(securityErrorText(new ApiError(401, 'invalid password', undefined, [], { detail: 'invalid password' }))).toBe('Wrong password');
    expect(
      securityErrorText(
        new ApiError(401, 'invalid two-step verification code', undefined, [], { detail: 'invalid two-step verification code' }),
      ),
    ).toBe('Wrong code');
  });
});

test('revoking a grant encodes the client id into one path segment', async () => {
  const realFetch = globalThis.fetch;
  let url = '';
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) => {
      url = String(input);
      return new Response(null, { status: 204 });
    },
    { preconnect: realFetch.preconnect },
  );
  try {
    await revokeOAuthGrant('app/../x?y');
  } finally {
    globalThis.fetch = realFetch;
  }
  expect(url).toBe('/api/v1/admin/oauth/grants/app%2F..%2Fx%3Fy');
});

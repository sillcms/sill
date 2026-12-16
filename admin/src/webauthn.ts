import type { PasskeyCreationOptions, PasskeyCredential } from './account-security';

function bytesFromBase64Url(value: string): ArrayBuffer {
  const base64 = value.replaceAll('-', '+').replaceAll('_', '/').padEnd(Math.ceil(value.length / 4) * 4, '=');
  const binary = atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes.buffer;
}

function base64Url(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  let binary = '';
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '');
}

export function passkeyCreationOptions(options: PasskeyCreationOptions): PublicKeyCredentialCreationOptions {
  const publicKey = options.publicKey;
  return {
    challenge: bytesFromBase64Url(publicKey.challenge),
    rp: publicKey.rp,
    user: { ...publicKey.user, id: bytesFromBase64Url(publicKey.user.id) },
    pubKeyCredParams: publicKey.pubKeyCredParams,
    ...(publicKey.timeout !== undefined && { timeout: publicKey.timeout }),
    ...(publicKey.excludeCredentials && { excludeCredentials: publicKey.excludeCredentials.map((credential) => ({ ...credential, id: bytesFromBase64Url(credential.id) })) }),
    ...(publicKey.authenticatorSelection && { authenticatorSelection: publicKey.authenticatorSelection }),
    ...(publicKey.attestation && { attestation: publicKey.attestation }),
  };
}

export async function createPasskey(options: PasskeyCreationOptions): Promise<PasskeyCredential> {
  const credential = await navigator.credentials.create({ publicKey: passkeyCreationOptions(options) });
  if (!(credential instanceof PublicKeyCredential) || !(credential.response instanceof AuthenticatorAttestationResponse)) {
    throw new Error('The browser did not create a passkey.');
  }
  return {
    id: credential.id,
    rawId: base64Url(credential.rawId),
    type: 'public-key',
    response: {
      attestationObject: base64Url(credential.response.attestationObject),
      clientDataJSON: base64Url(credential.response.clientDataJSON),
    },
    clientExtensionResults: credential.getClientExtensionResults(),
  };
}

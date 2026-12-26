export const bytes = (value: string) => new TextEncoder().encode(value).buffer;
export const assertionOptions = () => Response.json({ data: { publicKey: { challenge: 'YXNr', rpId: 'localhost', userVerification: 'required' } } });
export const creationOptions = () =>
  Response.json({
    data: {
      publicKey: {
        challenge: 'YXNr',
        rp: { id: 'localhost', name: 'Sill' },
        user: { id: 'dTE', name: 'a@example.com', displayName: 'A' },
        pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
      },
    },
  });

// The test DOM has no WebAuthn, so this puts a device in its place.
export function fakePasskeys() {
  class PublicKeyCredential {
    id = 'aWQ';
    type = 'public-key';
    rawId = bytes('id');
    response: unknown;
    constructor(response: unknown) {
      this.response = response;
    }
  }
  class AuthenticatorAssertionResponse {
    authenticatorData = bytes('data');
    clientDataJSON = bytes('client');
    signature = bytes('sig');
    userHandle = bytes('u1');
  }
  class AuthenticatorAttestationResponse {
    attestationObject = bytes('object');
    clientDataJSON = bytes('client');
  }
  const had = Object.getOwnPropertyDescriptor(navigator, 'credentials');
  const asked: unknown[] = [];
  const names = { PublicKeyCredential, AuthenticatorAssertionResponse, AuthenticatorAttestationResponse };
  Object.assign(globalThis, names);
  Object.assign(window, names);
  Object.defineProperty(navigator, 'credentials', {
    configurable: true,
    value: {
      get: async (options: unknown) => {
        asked.push(options);
        return new PublicKeyCredential(new AuthenticatorAssertionResponse());
      },
      create: async () => new PublicKeyCredential(new AuthenticatorAttestationResponse()),
    },
  });
  return {
    asked,
    restore: () => {
      for (const name of Object.keys(names)) {
        Reflect.deleteProperty(globalThis, name);
        Reflect.deleteProperty(window, name);
      }
      if (had) Object.defineProperty(navigator, 'credentials', had);
      else Reflect.deleteProperty(navigator, 'credentials');
    },
  };
}

export const assertion = {
  id: 'aWQ',
  rawId: 'aWQ',
  type: 'public-key',
  response: { authenticatorData: 'ZGF0YQ', clientDataJSON: 'Y2xpZW50', signature: 'c2ln', userHandle: 'dTE' },
};


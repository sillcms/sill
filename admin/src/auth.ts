import { z } from 'zod';

// Lengths copy the two-step request body in api/openapi/admin.json.
export const CodeSchema = z
  .object({ code: z.string().trim(), recovery: z.boolean() })
  .superRefine(({ code, recovery }, ctx) => {
    if (recovery && code.length !== 12) {
      ctx.addIssue({ code: 'custom', path: ['code'], message: 'Enter a 12-character recovery code.' });
    } else if (!recovery && code.length !== 6) {
      ctx.addIssue({ code: 'custom', path: ['code'], message: 'Enter the 6-digit code from your authenticator app.' });
    }
  });
export type CodeForm = z.infer<typeof CodeSchema>;

// The key from an otpauth:// URI, in groups of four so it is easier to type
// into an authenticator app by hand.
export function setupKey(uri: string): string {
  let secret = '';
  try {
    secret = new URL(uri).searchParams.get('secret') ?? '';
  } catch {
    return '';
  }
  return secret.match(/.{1,4}/g)?.join(' ') ?? '';
}

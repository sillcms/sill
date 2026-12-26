import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation } from '@tanstack/react-query';
import { useEffect, useId, useRef, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import {
  getPasskeyProof,
  passkeysSupported,
  securityErrorText,
  trustedProofRequired,
  type TwoFactorProof,
} from './account-security';
import { applyServerErrors } from './form-errors';
import { Button } from './ui/Button';
import { Field, FormAlert, Input } from './ui/Field';
import { Dialog } from './ui/Overlay';

const ProofSchema = z
  .object({
    method: z.enum(['password', 'code']),
    secret: z.string(),
  })
  .superRefine(({ method, secret }, ctx) => {
    if (!secret) {
      ctx.addIssue({
        code: 'custom',
        path: ['secret'],
        message: method === 'password' ? 'Enter your password.' : 'Enter the 6-digit code from your authenticator app.',
      });
    } else if (method === 'code' && secret.trim().length !== 6) {
      ctx.addIssue({ code: 'custom', path: ['secret'], message: 'Enter the 6-digit code from your authenticator app.' });
    }
  });
type ProofForm = z.infer<typeof ProofSchema>;

export function ProofDialog<T>({
  title,
  description,
  allowCode = false,
  submit,
  onSuccess,
  onClose,
}: {
  title: string;
  description: string;
  allowCode?: boolean;
  // signal aborts when the dialog closes.
  submit: (proof: TwoFactorProof, signal: AbortSignal) => Promise<T>;
  onSuccess: (result: T) => void;
  onClose: () => void;
}) {
  const formId = useId();
  const [trustedPassword, setTrustedPassword] = useState('');
  const [secondMethod, setSecondMethod] = useState<'code' | 'passkey'>('code');
  const {
    register,
    handleSubmit,
    reset,
    setError,
    watch,
    formState: { errors },
  } = useForm<ProofForm>({
    resolver: zodResolver(ProofSchema),
    defaultValues: { method: 'password', secret: '' },
  });
  const method = watch('method');
  const needsSecond = trustedPassword !== '';
  const showError = (err: Error) => {
    if (!applyServerErrors(err, setError, ['secret'])) setError('root.server', { message: securityErrorText(err) });
  };
  const finish = (result: T) => {
    setTrustedPassword('');
    proofMutation.reset();
    passkeyProof.reset();
    onSuccess(result);
  };
  // A dialog that closes takes its prompt along, so a passkey that answers late
  // can't make a change that nobody sees any more.
  const running = useRef<AbortController>(null);
  useEffect(() => () => running.current?.abort(), []);
  const closing = () => {
    running.current = new AbortController();
    return running.current.signal;
  };
  const proofMutation = useMutation({
    mutationFn: (proof: TwoFactorProof) => submit(proof, closing()),
    gcTime: 0,
    meta: { errorToast: false },
    onError: (err, proof) => {
      if (trustedProofRequired(err) && proof.password) {
        setTrustedPassword(proof.password);
        setSecondMethod('code');
        reset({ method: 'code', secret: '' });
        return;
      }
      showError(err);
    },
  });
  const passkeyProof = useMutation({
    mutationFn: async () => {
      const signal = closing();
      const credential = await getPasskeyProof(signal);
      return submit({ password: trustedPassword, passkey: credential }, signal);
    },
    gcTime: 0,
    meta: { errorToast: false },
    onError: showError,
  });
  const switchMethod = (next: ProofForm['method']) => reset({ method: next, secret: '' });
  const close = () => {
    setTrustedPassword('');
    onClose();
  };
  const busy = proofMutation.isPending || passkeyProof.isPending;

  return (
    <Dialog
      open
      title={title}
      description={needsSecond ? 'This browser skipped the second step at sign-in. Enter a current authenticator code or use a passkey.' : description}
      onOpenChange={(open) => !open && close()}
      footer={
        <>
          <Button onClick={close}>Cancel</Button>
          {needsSecond && secondMethod === 'passkey' ? (
            <Button variant="primary" busy={busy} onClick={() => passkeyProof.mutate(undefined, { onSuccess: finish })}>
              {busy ? 'Checking…' : 'Use a passkey'}
            </Button>
          ) : (
            <Button type="submit" form={formId} variant="primary" busy={busy}>
              Continue
            </Button>
          )}
        </>
      }
    >
      <form
        id={formId}
        noValidate
        onSubmit={handleSubmit((values) => {
          const proof: TwoFactorProof = needsSecond
            ? { password: trustedPassword, code: values.secret.trim() }
            : values.method === 'password'
              ? { password: values.secret }
              : { code: values.secret.trim() };
          proofMutation.mutate(proof, { onSuccess: finish });
        })}
      >
        <FormAlert errors={errors} />
        {needsSecond ? (
          <>
            {secondMethod === 'code' && (
              <Field label="Authenticator code" error={errors.secret?.message}>
                <Input type="text" inputMode="numeric" autoComplete="one-time-code" maxLength={6} {...register('secret')} />
              </Field>
            )}
            {passkeysSupported() && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => {
                  setSecondMethod(secondMethod === 'code' ? 'passkey' : 'code');
                  reset({ method: 'code', secret: '' });
                }}
              >
                {secondMethod === 'code' ? 'Use a passkey instead' : 'Use an authenticator code instead'}
              </Button>
            )}
          </>
        ) : (
          <>
            <Field label={method === 'password' ? 'Password' : 'Authenticator code'} error={errors.secret?.message}>
              {method === 'password' ? (
                <Input type="password" autoComplete="current-password" {...register('secret')} />
              ) : (
                <Input type="text" inputMode="numeric" autoComplete="one-time-code" maxLength={6} {...register('secret')} />
              )}
            </Field>
            {allowCode && (
              <Button variant="ghost" size="sm" onClick={() => switchMethod(method === 'password' ? 'code' : 'password')}>
                {method === 'password' ? 'Use an authenticator code instead' : 'Use your password instead'}
              </Button>
            )}
          </>
        )}
      </form>
    </Dialog>
  );
}


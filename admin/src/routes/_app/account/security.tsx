import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import {
  beginPasskeyRegistration,
  createPasskey,
  deletePasskey,
  disableTwoFactor,
  finishPasskeyRegistration,
  getPasskeyProof,
  type Passkey,
  type PasskeyCredential,
  passkeysQuery,
  passkeysSupported,
  qrPicture,
  regenerateRecoveryCodes,
  removeTrustedBrowser,
  removeTrustedBrowsers,
  renamePasskey,
  accountSecurityKeys,
  securityErrorText,
  trustedBrowsersQuery,
  trustedProofRequired,
  type TwoFactorProof,
  type TwoFactorStatus,
  twoFactorStatusQuery,
  verifyAuthenticatorEnrollment,
} from '../../../account-security';
import { AccountSecurityPage as AccountLayout } from '../../../account-security-layout';
import { sessionQuery, startTwoFactorEnrollment } from '../../../api';
import { setupKey } from '../../../auth';
import { applyServerErrors } from '../../../form-errors';
import { formatDate } from '../../../format';
import { showToast } from '../../../toast';
import { Badge } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { Field, FormAlert, Input } from '../../../ui/Field';
import { Dialog } from '../../../ui/Overlay';
import { Card, EmptyState, LoadError } from '../../../ui/Page';
import { Table } from '../../../ui/Table';
import '../../../account.css';
import '../../../screens.css';

export const Route = createFileRoute('/_app/account/security')({
  loader: ({ context }) => {
    void context.queryClient.query(twoFactorStatusQuery).catch(noop);
    void context.queryClient.query(passkeysQuery).catch(noop);
  },
  component: AccountSecurityPage,
});

function AccountSecurityPage() {
  const status = useQuery(twoFactorStatusQuery);
  const passkeys = useQuery(passkeysQuery);
  const { data: profile } = useQuery(sessionQuery);

  return (
    <AccountLayout profile={profile} title="Account security" sub="Protect your sign-in with an authenticator app and passkeys.">
      {profile?.password_changed_at && !profile.impersonation && (
        <p className="pg-note">Password last changed: {formatDate(profile.password_changed_at)}</p>
      )}
      {status.isPending ? (
        <Card title="Authenticator app">
          <p className="pg-note">Loading…</p>
        </Card>
      ) : status.isError || !status.data ? (
        <Card title="Authenticator app">
          <LoadError what="your two-step verification settings" onRetry={() => void status.refetch()} />
        </Card>
      ) : (
        <AuthenticatorCard status={status.data} />
      )}
      {passkeys.isPending ? (
        <Card title="Passkeys">
          <p className="pg-note">Loading…</p>
        </Card>
      ) : passkeys.isError ? (
        <Card title="Passkeys">
          <LoadError what="your passkeys" onRetry={() => void passkeys.refetch()} />
        </Card>
      ) : (
        <PasskeysCard passkeys={passkeys.data ?? null} secondStep={status.data?.allowed_methods.includes('passkey') ?? true} />
      )}
      {/* The API keeps the list from someone who views as this user. */}
      {status.data?.allow_trusted_browsers && profile && !profile.impersonation && <TrustedBrowsersCard />}
    </AccountLayout>
  );
}

function AuthenticatorCard({ status }: { status: TwoFactorStatus }) {
  const queryClient = useQueryClient();
  const [proofAction, setProofAction] = useState<'enable' | 'disable' | 'recovery' | null>(null);
  const [enrollment, setEnrollment] = useState<{ uri: string; recovery_codes: string[] } | null>(null);
  const [newCodes, setNewCodes] = useState<string[] | null>(null);
  const counts = status.allowed_methods.includes('totp');
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: accountSecurityKeys.twoFactor() });
    void queryClient.invalidateQueries({ queryKey: accountSecurityKeys.trustedBrowsers() });
    // The session says whether a deadline to set up a second step still runs.
    void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey, exact: true });
  };

  return (
    <Card
      title="Authenticator app"
      description="Use a one-time code from an authenticator app as a second sign-in step."
      footer={
        enrollment ? undefined : (
          <>
            {!status.enabled && counts && (
              <Button variant="primary" onClick={() => setProofAction('enable')}>
                Turn on
              </Button>
            )}
            {status.enabled && (
              <>
                <Button onClick={() => setProofAction('recovery')}>Generate new recovery codes</Button>
                {!status.required && (
                  <Button variant="danger" onClick={() => setProofAction('disable')}>
                    Turn off
                  </Button>
                )}
              </>
            )}
          </>
        )
      }
    >
      <dl className="pg-dl">
        <div className="pg-dl-row">
          <dt>Status</dt>
          <dd>
            <Badge tone={status.enabled ? 'ok' : 'default'}>{status.enabled ? 'On' : 'Off'}</Badge>{' '}
            {status.required && <Badge tone="warn">Required by your role</Badge>}
          </dd>
        </div>
        {status.enabled && (
          <div className="pg-dl-row">
            <dt>Recovery codes left</dt>
            <dd>{status.recovery_codes_remaining}</dd>
          </div>
        )}
      </dl>
      {!counts && <p className="pg-note">This site does not count an authenticator app as a second step. Use a passkey instead.</p>}

      {enrollment && (
        <EnrollmentPanel
          uri={enrollment.uri}
          recoveryCodes={enrollment.recovery_codes}
          onDone={() => {
            setEnrollment(null);
            refresh();
            showToast('Authenticator app turned on.');
          }}
          onCancel={() => setEnrollment(null)}
        />
      )}
      {newCodes && <NewRecoveryCodes codes={newCodes} onDone={() => setNewCodes(null)} />}

      {proofAction === 'enable' && (
        <ProofDialog
          title="Turn on two-step verification"
          description="Enter your password to create an authenticator setup key."
          submit={(proof) => startTwoFactorEnrollment(proof)}
          onSuccess={(result) => {
            setEnrollment(result);
            setProofAction(null);
          }}
          onClose={() => setProofAction(null)}
        />
      )}
      {proofAction === 'disable' && (
        <ProofDialog
          title="Turn off two-step verification"
          description="Confirm with your password or a current authenticator code."
          allowCode
          submit={(proof) => disableTwoFactor(proof)}
          onSuccess={() => {
            setProofAction(null);
            setNewCodes(null);
            refresh();
            showToast('Authenticator app turned off.');
          }}
          onClose={() => setProofAction(null)}
        />
      )}
      {proofAction === 'recovery' && (
        <ProofDialog
          title="Generate new recovery codes"
          description="Confirm with your password or a current authenticator code. Your old recovery codes stop working."
          allowCode
          submit={(proof) => regenerateRecoveryCodes(proof)}
          onSuccess={(codes) => {
            setProofAction(null);
            setNewCodes(codes);
            refresh();
          }}
          onClose={() => setProofAction(null)}
        />
      )}
    </Card>
  );
}

const EnrollmentCodeSchema = z.object({
  code: z.string().trim().length(6, 'Enter the 6-digit code from your authenticator app.'),
});
type EnrollmentCodeForm = z.infer<typeof EnrollmentCodeSchema>;

function EnrollmentPanel({
  uri,
  recoveryCodes,
  onDone,
  onCancel,
}: {
  uri: string;
  recoveryCodes: string[];
  onDone: () => void;
  onCancel: () => void;
}) {
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<EnrollmentCodeForm>({
    resolver: zodResolver(EnrollmentCodeSchema),
    defaultValues: { code: '' },
  });
  const verify = useMutation({
    mutationFn: verifyAuthenticatorEnrollment,
    gcTime: 0,
    meta: { errorToast: false },
    onError: (err) => {
      if (!applyServerErrors(err, setError, ['code'])) setError('root.server', { message: securityErrorText(err) });
    },
  });

  return (
    <div className="auth-setup">
      <div className="pg-grid">
        <div>
          <QRCode value={uri} />
          <p className="pg-note">Scan the QR code with your authenticator app.</p>
        </div>
        <div>
          <p>
            <strong>Or type this setup key</strong>
          </p>
          <code className="auth-key">{setupKey(uri)}</code>
          <p className="pg-note">The key is case-insensitive in most authenticator apps.</p>
        </div>
      </div>
      <RecoveryCodes codes={recoveryCodes} />
      <form
        aria-label="Finish turning on two-step verification"
        noValidate
        onSubmit={handleSubmit((values) => verify.mutate(values.code, { onSuccess: onDone }))}
      >
        <FormAlert errors={errors} />
        <Field label="Authenticator code" error={errors.code?.message}>
          <Input type="text" inputMode="numeric" autoComplete="one-time-code" maxLength={6} {...register('code')} />
        </Field>
        <div className="pg-row">
          <Button type="submit" variant="primary" busy={verify.isPending}>
            Verify and turn on
          </Button>
          <Button onClick={onCancel}>Cancel</Button>
        </div>
      </form>
    </div>
  );
}

function QRCode({ value }: { value: string }) {
  const picture = useMemo(() => qrPicture(value), [value]);
  return (
    <svg
      role="img"
      aria-label="QR code for the authenticator setup key"
      viewBox={`0 0 ${picture.size} ${picture.size}`}
      width="192"
      height="192"
      className="auth-qr"
    >
      <rect width="100%" height="100%" fill="#fff" />
      <path d={picture.path} fill="#000" />
    </svg>
  );
}

function RecoveryCodes({ codes }: { codes: string[] }) {
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(codes.join('\n'));
      showToast('Recovery codes copied.');
    } catch {
      showToast('Could not copy the recovery codes.');
    }
  };
  const download = () => {
    const url = URL.createObjectURL(new Blob([`${codes.join('\n')}\n`], { type: 'text/plain' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = 'sill-recovery-codes.txt';
    link.click();
    URL.revokeObjectURL(url);
  };

  return (
    <section aria-label="Recovery codes">
      <p>
        <strong>Save these recovery codes</strong>
      </p>
      <p className="pg-note">They are shown once. Each code can sign you in once if you lose your authenticator.</p>
      <ul className="auth-codes">
        {codes.map((code) => (
          <li key={code}>
            <code>{code}</code>
          </li>
        ))}
      </ul>
      <div className="pg-row">
        <Button size="sm" onClick={() => void copy()}>
          Copy
        </Button>
        <Button size="sm" onClick={download}>
          Download
        </Button>
      </div>
    </section>
  );
}

function NewRecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  return (
    <div className="auth-setup">
      <RecoveryCodes codes={codes} />
      <div className="pg-row">
        <Button variant="primary" onClick={onDone}>
          Done
        </Button>
      </div>
    </div>
  );
}

const ProofSchema = z
  .object({
    method: z.enum(['password', 'code']),
    secret: z.string().trim(),
  })
  .superRefine(({ method, secret }, ctx) => {
    if (!secret) {
      ctx.addIssue({
        code: 'custom',
        path: ['secret'],
        message: method === 'password' ? 'Enter your password.' : 'Enter the 6-digit code from your authenticator app.',
      });
    } else if (method === 'code' && secret.length !== 6) {
      ctx.addIssue({ code: 'custom', path: ['secret'], message: 'Enter the 6-digit code from your authenticator app.' });
    }
  });
type ProofForm = z.infer<typeof ProofSchema>;

function ProofDialog<T>({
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
            ? { password: trustedPassword, code: values.secret }
            : values.method === 'password'
              ? { password: values.secret }
              : { code: values.secret };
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

function PasskeysCard({ passkeys, secondStep }: { passkeys: Passkey[] | null; secondStep: boolean }) {
  const queryClient = useQueryClient();
  const supported = passkeysSupported();
  const [adding, setAdding] = useState(false);
  const [naming, setNaming] = useState<PasskeyCredential | null>(null);
  const [renaming, setRenaming] = useState<Passkey | null>(null);
  const [removing, setRemoving] = useState<Passkey | null>(null);
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: accountSecurityKeys.passkeys() });
    void queryClient.invalidateQueries({ queryKey: accountSecurityKeys.trustedBrowsers() });
    void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey, exact: true });
  };

  if (passkeys === null) {
    return (
      <Card title="Passkeys" description="Sign in with a fingerprint, face, PIN or security key.">
        <EmptyState title="Passkeys are not turned on for this server." />
      </Card>
    );
  }

  return (
    <Card
      title="Passkeys"
      description="Sign in with a fingerprint, face, PIN or security key."
      actions={
        supported ? (
          <Button variant="primary" onClick={() => setAdding(true)}>
            Add a passkey
          </Button>
        ) : undefined
      }
    >
      {supported === false && <p className="pg-note">This browser does not support passkeys.</p>}
      {!secondStep && (
        <p className="pg-note">On this site a passkey replaces your password but does not count as a second step. Use an authenticator app for that.</p>
      )}
      {passkeys.length === 0 ? (
        <EmptyState title="No passkeys yet." />
      ) : (
        <div className="pg-tbl pg-stack">
          <Table label="Your passkeys">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Added</th>
                <th scope="col">Last used</th>
                <th scope="col" className="pg-act auth-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {passkeys.map((passkey) => (
                <tr key={passkey.id}>
                  <td data-label="Name">{passkey.name}</td>
                  <td className="pg-mut" data-label="Added">
                    {formatDate(passkey.created_at)}
                  </td>
                  <td className="pg-mut" data-label="Last used">
                    {passkey.last_used_at ? formatDate(passkey.last_used_at) : 'Never'}
                  </td>
                  <td className="pg-act auth-act">
                    <div className="pg-row pg-end">
                      <Button size="sm" aria-label={`Rename ${passkey.name}`} onClick={() => setRenaming(passkey)}>
                        Rename
                      </Button>
                      <Button size="sm" variant="danger" aria-label={`Remove ${passkey.name}`} onClick={() => setRemoving(passkey)}>
                        Remove
                      </Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
        </div>
      )}

      {adding && (
        <ProofDialog
          title="Add a passkey"
          description="Enter your password, then follow your browser's passkey prompt."
          submit={async (proof, signal) => {
            const options = await beginPasskeyRegistration(proof, signal);
            return createPasskey(options, signal);
          }}
          onSuccess={(credential) => {
            setAdding(false);
            setNaming(credential);
          }}
          onClose={() => setAdding(false)}
        />
      )}
      {naming && (
        <PasskeyNameDialog
          title="Name this passkey"
          description="Use a name that helps you remember the device, such as Laptop."
          initialName=""
          submitLabel="Add passkey"
          submit={(name) => finishPasskeyRegistration(name, naming)}
          onSuccess={() => {
            setNaming(null);
            refresh();
            showToast('Passkey added.');
          }}
          onClose={() => setNaming(null)}
        />
      )}
      {renaming && (
        <PasskeyNameDialog
          title="Rename passkey"
          description="Use a name that helps you remember the device."
          initialName={renaming.name}
          submitLabel="Rename"
          submit={(name) => renamePasskey(renaming.id, name)}
          onSuccess={() => {
            setRenaming(null);
            refresh();
            showToast('Passkey renamed.');
          }}
          onClose={() => setRenaming(null)}
        />
      )}
      {removing && (
        <ProofDialog
          title={`Remove ${removing.name}?`}
          description="Enter your password to remove this passkey. You can add it again later."
          submit={(proof) => deletePasskey(removing.id, proof)}
          onSuccess={() => {
            setRemoving(null);
            refresh();
            showToast('Passkey removed.');
          }}
          onClose={() => setRemoving(null)}
        />
      )}
    </Card>
  );
}

function TrustedBrowsersCard() {
  const queryClient = useQueryClient();
  const browsers = useQuery(trustedBrowsersQuery);
  const remove = useMutation({
    mutationFn: (id: string | 'all') => (id === 'all' ? removeTrustedBrowsers() : removeTrustedBrowser(id)),
    onSuccess: (_, id) => {
      showToast(id === 'all' ? 'No browser is trusted any more.' : 'Trusted browser removed.');
      return queryClient.invalidateQueries({ queryKey: accountSecurityKeys.trustedBrowsers() });
    },
    meta: { errorMessage: 'Could not remove the trusted browser.' },
  });

  return (
    <Card
      title="Trusted browsers"
      description="These browsers ask only for your password for 30 days. Changing your password or a second step removes them."
      actions={
        browsers.data?.length ? (
          <Button busy={remove.isPending && remove.variables === 'all'} onClick={() => remove.mutate('all')}>
            Remove all
          </Button>
        ) : undefined
      }
    >
      {browsers.isPending ? (
        <p className="pg-note">Loading…</p>
      ) : !browsers.data ? (
        <LoadError what="your trusted browsers" onRetry={() => void browsers.refetch()} />
      ) : browsers.data.length === 0 ? (
        <EmptyState title="No trusted browsers." />
      ) : (
        <div className="pg-tbl pg-stack">
          <Table label="Your trusted browsers">
            <thead>
              <tr>
                <th scope="col">Browser</th>
                <th scope="col">Added</th>
                <th scope="col">Last used</th>
                <th scope="col">Trusted until</th>
                <th scope="col" className="pg-act auth-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {browsers.data.map((browser) => (
                <tr key={browser.id}>
                  <td data-label="Browser">
                    {browser.device} {browser.current && <Badge tone="ok">This browser</Badge>}
                  </td>
                  <td className="pg-mut" data-label="Added">
                    {formatDate(browser.created_at)}
                  </td>
                  <td className="pg-mut" data-label="Last used">
                    {browser.last_used_at ? formatDate(browser.last_used_at) : 'Not yet'}
                  </td>
                  <td className="pg-mut" data-label="Trusted until">
                    {formatDate(browser.expires_at)}
                  </td>
                  <td className="pg-act auth-act">
                    <div className="pg-row pg-end">
                      <Button
                        size="sm"
                        variant="danger"
                        aria-label={`Remove ${browser.device}, added ${formatDate(browser.created_at)}`}
                        busy={remove.isPending && remove.variables === browser.id}
                        onClick={() => remove.mutate(browser.id)}
                      >
                        Remove
                      </Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
        </div>
      )}
    </Card>
  );
}

const PasskeyNameSchema = z.object({
  name: z.string().trim().max(64, 'Use at most 64 characters.'),
});
type PasskeyNameForm = z.infer<typeof PasskeyNameSchema>;

function PasskeyNameDialog({
  title,
  description,
  initialName,
  submitLabel,
  submit,
  onSuccess,
  onClose,
}: {
  title: string;
  description: string;
  initialName: string;
  submitLabel: string;
  submit: (name: string) => Promise<unknown>;
  onSuccess: () => void;
  onClose: () => void;
}) {
  const formId = useId();
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<PasskeyNameForm>({
    resolver: zodResolver(PasskeyNameSchema),
    defaultValues: { name: initialName },
  });
  const save = useMutation({
    mutationFn: (values: PasskeyNameForm) => submit(values.name),
    gcTime: 0,
    meta: { errorToast: false },
    onError: (err) => {
      if (!applyServerErrors(err, setError, ['name'])) setError('root.server', { message: securityErrorText(err) });
    },
  });

  return (
    <Dialog
      open
      title={title}
      description={description}
      onOpenChange={(open) => !open && onClose()}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" form={formId} variant="primary" busy={save.isPending}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form
        id={formId}
        noValidate
        onSubmit={handleSubmit((values) =>
          save.mutate(values, {
            onSuccess: () => {
              save.reset();
              onSuccess();
            },
          }),
        )}
      >
        <FormAlert errors={errors} />
        <Field label="Name" error={errors.name?.message}>
          <Input type="text" autoComplete="off" maxLength={64} placeholder="Laptop" {...register('name')} />
        </Field>
      </form>
    </Dialog>
  );
}

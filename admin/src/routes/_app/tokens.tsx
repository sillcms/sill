import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { Dialog } from '../../editor/Dialog';
import { applyServerErrors } from '../../form-errors';
import { showToast } from '../../toast';
import { createToken, type CreatedToken, EXPIRY_PRESETS, myTokensQuery, revokeToken, type Token, tokenKeys } from '../../users';

export const Route = createFileRoute('/_app/tokens')({
  loader: ({ context }) => {
    void context.queryClient.query(myTokensQuery).catch(noop);
  },
  component: TokensPage,
});

const TokenSchema = z.object({
  // The server counts the limit in UTF-8 bytes.
  name: z
    .string()
    .trim()
    .refine((s) => new TextEncoder().encode(s).length <= 100, 'Use a shorter name (at most 100 bytes).'),
  expiry: z.enum(['30', '90', '365', 'never']),
});
type TokenForm = z.infer<typeof TokenSchema>;

function TokensPage() {
  const queryClient = useQueryClient();
  const { data, isPending, isError } = useQuery(myTokensQuery);
  const [created, setCreated] = useState<CreatedToken | null>(null);
  const [revoking, setRevoking] = useState<Token | null>(null);
  const {
    register,
    handleSubmit,
    reset: resetForm,
    setError,
    formState: { errors },
  } = useForm<TokenForm>({
    resolver: zodResolver(TokenSchema),
    defaultValues: { name: '', expiry: '90' },
  });
  // gcTime 0 and reset() drop the response from the mutation cache, so the
  // secret lives only in this component's state until the editor dismisses it.
  const create = useMutation({
    mutationFn: (values: TokenForm) => createToken(values.name, values.expiry),
    gcTime: 0,
    meta: { errorToast: false },
    onError: (err) => applyServerErrors(err, setError, ['name']),
  });
  const revoke = useMutation({
    mutationFn: (token: Token) => revokeToken(token.id),
    onSuccess: (_, token) => {
      showToast(`Revoked “${token.name || 'Unnamed token'}”.`);
      void queryClient.invalidateQueries({ queryKey: tokenKeys.mine() });
    },
    onSettled: () => setRevoking(null),
  });

  return (
    <section className="entries">
      <h1>API tokens</h1>
      <p className="hint">A token acts as you, with your role, for scripts and integrations.</p>

      {created ? (
        <NewSecret token={created} onDone={() => setCreated(null)} />
      ) : (
        <form
          className="filters"
          aria-label="Create a token"
          noValidate
          onSubmit={handleSubmit((values) =>
            create.mutate(values, {
              onSuccess: (token) => {
                setCreated(token);
                create.reset();
                resetForm();
                void queryClient.invalidateQueries({ queryKey: tokenKeys.mine() });
              },
            }),
          )}
        >
          <label>
            Name
            <input
              type="text"
              autoComplete="off"
              {...register('name')}
              aria-invalid={errors.name ? true : undefined}
              aria-describedby={errors.name ? 'token-name-error' : undefined}
            />
          </label>
          <label>
            Expires after
            <select {...register('expiry')}>
              {Object.entries(EXPIRY_PRESETS).map(([value, label]) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
            </select>
          </label>
          <button type="submit" disabled={create.isPending}>
            Create token
          </button>
          {errors.name && (
            <p id="token-name-error" className="form-error">
              {errors.name.message}
            </p>
          )}
          <p role="alert" className="form-error">
            {errors.root?.server?.message}
          </p>
        </form>
      )}

      {isPending ? (
        <p>Loading…</p>
      ) : isError ? (
        <p role="alert">Could not load your tokens.</p>
      ) : (
        <table>
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Created</th>
              <th scope="col">Last used</th>
              <th scope="col">Expires</th>
              <th scope="col">Actions</th>
            </tr>
          </thead>
          <tbody>
            {data.length === 0 && (
              <tr>
                <td colSpan={5}>You have no tokens.</td>
              </tr>
            )}
            {data.map((token) => (
              <tr key={token.id}>
                <td>{token.name || 'Unnamed token'}</td>
                <td>{new Date(token.created_at).toLocaleString()}</td>
                <td>{token.last_used_at ? new Date(token.last_used_at).toLocaleString() : 'Never'}</td>
                <td>{token.expires_at ? new Date(token.expires_at).toLocaleString() : 'Never'}</td>
                <td className="row-actions">
                  <button type="button" disabled={revoke.isPending} onClick={() => setRevoking(token)}>
                    Revoke
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <Dialog open={revoking !== null} title="Revoke this token?" role="alertdialog" onClose={() => setRevoking(null)}>
        <p>Anything that uses “{revoking?.name || 'Unnamed token'}” stops working at once. This cannot be undone.</p>
        <div className="row-actions">
          <button type="button" disabled={revoke.isPending} onClick={() => revoking && revoke.mutate(revoking)}>
            Revoke
          </button>
          <button type="button" onClick={() => setRevoking(null)}>
            Cancel
          </button>
        </div>
      </Dialog>
    </section>
  );
}

function NewSecret({ token, onDone }: { token: CreatedToken; onDone: () => void }) {
  const [shown, setShown] = useState(false);
  return (
    <div>
      <p>
        Copy the token for “{token.name || 'Unnamed token'}” now. It is shown only once; if you lose it, revoke it and
        create another.
      </p>
      <input
        type={shown ? 'text' : 'password'}
        readOnly
        value={token.token}
        aria-label="New token"
        autoComplete="off"
        spellCheck={false}
      />
      <div className="row-actions">
        <button type="button" onClick={() => setShown(!shown)}>
          {shown ? 'Hide' : 'Show'}
        </button>
        <button
          type="button"
          onClick={() =>
            // navigator.clipboard is undefined outside a secure context.
            Promise.resolve()
              .then(() => navigator.clipboard.writeText(token.token))
              .then(
              () => showToast('Token copied.'),
              () => showToast('Could not copy. Show the token and copy it by hand.'),
            )
          }
        >
          Copy
        </button>
        <button type="button" onClick={onDone}>
          Done
        </button>
      </div>
    </div>
  );
}

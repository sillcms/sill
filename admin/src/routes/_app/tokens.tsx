import { zodResolver } from '@hookform/resolvers/zod';
import { noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { applyServerErrors } from '../../form-errors';
import { showToast } from '../../toast';
import { Button } from '../../ui/Button';
import { Field, Input } from '../../ui/Field';
import { Dialog, DialogClose } from '../../ui/Overlay';
import { Card, EmptyState, LoadError, Page, PageHeader, SkeletonRows } from '../../ui/Page';
import { Select } from '../../ui/Select';
import { Table } from '../../ui/Table';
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

const EXPIRY_OPTIONS = Object.entries(EXPIRY_PRESETS).map(([value, label]) => ({ value, label }));

function when(iso: string | null | undefined): string {
  return iso ? new Date(iso).toLocaleString() : 'Never';
}

function TokensPage() {
  const queryClient = useQueryClient();
  const { data, isPending, isError, refetch } = useQuery(myTokensQuery);
  const [created, setCreated] = useState<CreatedToken | null>(null);
  const [revoking, setRevoking] = useState<Token | null>(null);
  const {
    register,
    control,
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
    <Page>
      <PageHeader title="API tokens" sub="A token acts as you, with your role, for scripts and integrations." />

      {created ? (
        <NewSecret token={created} onDone={() => setCreated(null)} />
      ) : (
        <form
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
          <Card
            title="Create a token"
            footer={
              <Button type="submit" variant="primary" disabled={create.isPending}>
                Create token
              </Button>
            }
          >
            <div className="pg-grid">
              <Field label="Name" error={errors.name?.message}>
                <Input type="text" autoComplete="off" {...register('name')} />
              </Field>
              <Controller
                control={control}
                name="expiry"
                render={({ field }) => (
                  <Select
                    label="Expires after"
                    options={EXPIRY_OPTIONS}
                    value={field.value}
                    onValueChange={field.onChange}
                  />
                )}
              />
            </div>
            {errors.root?.server?.message && (
              <p role="alert" className="pg-alert">
                {errors.root.server.message}
              </p>
            )}
          </Card>
        </form>
      )}

      {isError && !data ? (
        <div className="ui-tbl-wrap">
          <LoadError what="your tokens" onRetry={() => void refetch()} />
        </div>
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label="Your tokens">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Created</th>
                <th scope="col">Last used</th>
                <th scope="col">Expires</th>
                <th scope="col" className="pg-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {isPending && <SkeletonRows cols={5} />}
              {data?.map((token) => (
                <tr key={token.id}>
                  <td>{token.name || 'Unnamed token'}</td>
                  <td className="pg-mut" data-label="Created">{when(token.created_at)}</td>
                  <td className="pg-mut" data-label="Last used">{when(token.last_used_at)}</td>
                  <td className="pg-mut" data-label="Expires">{when(token.expires_at)}</td>
                  <td className="pg-act">
                    <Button size="sm" variant="ghost" disabled={revoke.isPending} onClick={() => setRevoking(token)}>
                      Revoke
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
          {data?.length === 0 && <EmptyState title="You have no tokens." />}
        </div>
      )}

      <Dialog
        open={revoking !== null}
        onOpenChange={(open) => !open && setRevoking(null)}
        size="sm"
        title="Revoke this token?"
        description={`Anything that uses “${revoking?.name || 'Unnamed token'}” stops working at once. This cannot be undone.`}
        footer={
          <>
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
            <Button variant="danger" disabled={revoke.isPending} onClick={() => revoking && revoke.mutate(revoking)}>
              Revoke
            </Button>
          </>
        }
      />
    </Page>
  );
}

function NewSecret({ token, onDone }: { token: CreatedToken; onDone: () => void }) {
  const [shown, setShown] = useState(false);
  return (
    <Card
      title="Copy your new token"
      description={`Copy the token for “${token.name || 'Unnamed token'}” now. It is shown only once; if you lose it, revoke it and create another.`}
      footer={
        <>
          <Button onClick={() => setShown(!shown)}>{shown ? 'Hide' : 'Show'}</Button>
          <Button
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
          </Button>
          <Button variant="primary" onClick={onDone}>
            Done
          </Button>
        </>
      }
    >
      <input
        className="ui-inp pg-mono"
        type={shown ? 'text' : 'password'}
        readOnly
        value={token.token}
        aria-label="New token"
        autoComplete="off"
        spellCheck={false}
      />
    </Card>
  );
}

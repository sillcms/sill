import { zodResolver } from '@hookform/resolvers/zod';
import { noop, type QueryClient, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { MoreHorizontal } from 'lucide-react';
import { useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { z } from 'zod';
import { sessionQuery } from '../../api';
import { can } from '../../capabilities';
import { applyServerErrors } from '../../form-errors';
import { formatDate, formatDateTime } from '../../format';
import { showToast } from '../../toast';
import { Badge } from '../../ui/Badge';
import { Button, IconButton } from '../../ui/Button';
import { Field, FormAlert, Input } from '../../ui/Field';
import { Menu, MenuItem } from '../../ui/Menu';
import { Dialog, DialogClose } from '../../ui/Overlay';
import { Card, EmptyState, LoadError, Page, PageHeader, PrevNext, SkeletonRows } from '../../ui/Page';
import { Select } from '../../ui/Select';
import { Table } from '../../ui/Table';
import {
  allTokensQuery,
  createToken,
  type CreatedToken,
  EXPIRY_PRESETS,
  myTokensQuery,
  type OwnedToken,
  renameToken,
  revokeAllUserTokens,
  revokeToken,
  rotateToken,
  type Token,
  tokenKeys,
  USERS_PAGE_SIZE,
} from '../../users';

export const Route = createFileRoute('/_app/tokens')({
  validateSearch: z.object({
    page: z.number().int().positive().default(1).catch(1),
  }),
  loaderDeps: ({ search }) => search,
  loader: tokensLoader,
  component: TokensPage,
});

export function tokensLoader({ context, deps }: { context: { queryClient: QueryClient }; deps: { page: number } }) {
  void context.queryClient.query(myTokensQuery).catch(noop);
  const me = context.queryClient.getQueryData(sessionQuery.queryKey);
  if (me && can(me.role, 'tokens:manage_any')) void context.queryClient.query(allTokensQuery(deps.page)).catch(noop);
}

const TokenSchema = z.object({
  // The server counts the limit in UTF-8 bytes.
  name: z
    .string()
    .trim()
    .refine((s) => new TextEncoder().encode(s).length <= 100, 'Use a shorter name (at most 100 bytes).'),
  expiry: z.enum(['30', '90', '365', 'never']),
  access: z.enum(['read', 'read_write']),
});
type TokenForm = z.infer<typeof TokenSchema>;

const EXPIRY_OPTIONS = Object.entries(EXPIRY_PRESETS).map(([value, label]) => ({ value, label }));
const ACCESS_OPTIONS = [
  { value: 'read', label: 'Read' },
  { value: 'read_write', label: 'Read and write' },
];

export function accessLabel(access: Token['access']): string {
  return access === 'read' ? 'Read' : 'Read and write';
}

export function tokenMask(token: Pick<Token, 'token_prefix' | 'token_last4'>): string {
  return token.token_last4 ? `${token.token_prefix}••••${token.token_last4}` : `${token.token_prefix}••••`;
}

function when(iso: string | null | undefined): string {
  return iso ? formatDateTime(iso) : 'Never';
}

function TokensPage() {
  const queryClient = useQueryClient();
  const { data: me } = useSuspenseQuery(sessionQuery);
  const { data, isPending, isError, refetch } = useQuery(myTokensQuery);
  const [created, setCreated] = useState<CreatedToken | null>(null);
  const [revoking, setRevoking] = useState<Token | null>(null);
  const [renaming, setRenaming] = useState<Token | null>(null);
  const [rotating, setRotating] = useState<Token | null>(null);
  const {
    register,
    control,
    handleSubmit,
    reset: resetForm,
    setError,
    formState: { errors },
  } = useForm<TokenForm>({
    resolver: zodResolver(TokenSchema),
    defaultValues: { name: '', expiry: '90', access: 'read_write' },
  });
  // gcTime 0 and reset() on create and rotate drop the response from the
  // mutation cache, so the secret lives only in this component's state until
  // the editor dismisses it.
  const create = useMutation({
    mutationFn: (values: TokenForm) => createToken(values.name, values.expiry, new Date(), values.access),
    gcTime: 0,
    meta: { errorToast: false },
    onError: (err) => applyServerErrors(err, setError, ['name']),
  });
  const revoke = useMutation({
    mutationFn: (token: Token) => revokeToken(token.id),
    onSuccess: (_, token) => {
      showToast(`Revoked “${token.name || 'Unnamed token'}”.`);
      void queryClient.invalidateQueries({ queryKey: tokenKeys.all });
    },
    onSettled: () => setRevoking(null),
  });
  const rename = useMutation({
    mutationFn: ({ token, name }: { token: Token; name: string }) => renameToken(token.id, name),
    onSuccess: () => {
      setRenaming(null);
      showToast('Token renamed.');
      void queryClient.invalidateQueries({ queryKey: tokenKeys.all });
    },
    meta: { errorMessage: 'Could not rename the token.' },
  });
  const rotate = useMutation({
    mutationFn: (token: Token) => rotateToken(token.id),
    gcTime: 0,
    meta: { errorMessage: 'Could not make a replacement token.' },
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
                void queryClient.invalidateQueries({ queryKey: tokenKeys.all });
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
                name="access"
                render={({ field }) => (
                  <Select
                    label="Access"
                    options={ACCESS_OPTIONS}
                    value={field.value}
                    onValueChange={field.onChange}
                  />
                )}
              />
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
            <FormAlert errors={errors} />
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
                <th scope="col">Access</th>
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
                  <td>
                    {token.name || 'Unnamed token'}
                    <span className="pg-sub pg-mono">{tokenMask(token)}</span>
                  </td>
                  <td data-label="Access">{accessLabel(token.access)}</td>
                  <td className="pg-mut" data-label="Last used">{token.last_used_at ? formatDateTime(token.last_used_at) : 'Not used yet'}</td>
                  <td className="pg-mut" data-label="Expires">
                    {token.expires_at && new Date(token.expires_at) < new Date() ? <Badge tone="err">Expired {formatDate(token.expires_at)}</Badge>
                      : token.expires_soon && token.expires_at ? <Badge tone="info">Expires {formatDate(token.expires_at)}</Badge>
                      : when(token.expires_at)}
                  </td>
                  <td className="pg-act">
                    <Menu
                      label={`Actions for ${token.name || 'unnamed token'}`}
                      trigger={
                        <IconButton label={`Actions for ${token.name || 'unnamed token'}`} disabled={revoke.isPending || rotate.isPending}>
                          <MoreHorizontal size={16} className="ui-icon" aria-hidden />
                        </IconButton>
                      }
                    >
                      <MenuItem onClick={() => setRenaming(token)}>Rename</MenuItem>
                      <MenuItem onClick={() => setRotating(token)}>Make a replacement…</MenuItem>
                      <MenuItem danger onClick={() => setRevoking(token)}>Revoke…</MenuItem>
                    </Menu>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
          {data?.length === 0 && <EmptyState title="You have no tokens." />}
        </div>
      )}
      {can(me.role, 'tokens:manage_any') && <EveryoneTokens />}

      {renaming && (
        <RenameDialog
          token={renaming}
          pending={rename.isPending}
          onSave={(name) => rename.mutate({ token: renaming, name })}
          onClose={() => setRenaming(null)}
        />
      )}
      <Dialog
        open={rotating !== null}
        onOpenChange={(open) => !open && setRotating(null)}
        size="sm"
        title={`Replace “${rotating?.name || 'Unnamed token'}”?`}
        description="The old token stops working at once. You get a new token with the same name, access and scopes, shown once."
        footer={
          <>
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
            <Button
              variant="primary"
              disabled={rotate.isPending}
              onClick={() =>
                rotating &&
                rotate.mutate(rotating, {
                  onSuccess: (token) => {
                    setRotating(null);
                    setCreated(token);
                    rotate.reset();
                    void queryClient.invalidateQueries({ queryKey: tokenKeys.all });
                  },
                })
              }
            >
              Make a replacement
            </Button>
          </>
        }
      />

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

function RenameDialog({
  token,
  pending,
  onSave,
  onClose,
}: {
  token: Token;
  pending: boolean;
  onSave: (name: string) => void;
  onClose: () => void;
}) {
  const [name, setName] = useState(token.name);
  const tooLong = new TextEncoder().encode(name.trim()).length > 100;
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      size="sm"
      title="Rename token"
      footer={
        <>
          <DialogClose>
            <Button>Cancel</Button>
          </DialogClose>
          <Button variant="primary" disabled={pending || tooLong} onClick={() => onSave(name.trim())}>
            Save
          </Button>
        </>
      }
    >
      <Field label="Name" error={tooLong ? 'Use a shorter name (at most 100 bytes).' : undefined}>
        <Input type="text" autoComplete="off" value={name} onChange={(e) => setName(e.target.value)} />
      </Field>
    </Dialog>
  );
}

function EveryoneTokens() {
  const { page } = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const { data, isPending, isError, refetch } = useQuery(allTokensQuery(page));
  const [revokingOwner, setRevokingOwner] = useState<OwnedToken | null>(null);
  const revokeAll = useMutation({
    mutationFn: (token: OwnedToken) => revokeAllUserTokens(token.user_id),
    onSuccess: (_, token) => {
      showToast(`Revoked every token of ${token.owner_name || token.owner_email}.`);
      void queryClient.invalidateQueries({ queryKey: tokenKeys.all });
    },
    onSettled: () => setRevokingOwner(null),
  });
  const total = data?.length ?? 0;

  return (
    <div className="pg-stack">
      <h2>Everyone’s tokens</h2>
      {isError ? (
        <LoadError what="everyone's tokens" onRetry={() => void refetch()} />
      ) : (
        <div className="pg-tbl pg-wide pg-stack">
          <Table label="Everyone's tokens">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Access</th>
                <th scope="col">Created by</th>
                <th scope="col">Last used</th>
                <th scope="col">Expires</th>
                <th scope="col" className="pg-act">
                  <span className="ui-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {isPending && <SkeletonRows cols={6} />}
              {data?.map((token) => (
                <tr key={token.id}>
                  <td>
                    {token.name || 'Unnamed token'}
                    <span className="pg-sub pg-mono">{tokenMask(token)}</span>
                  </td>
                  <td data-label="Access">{accessLabel(token.access)}</td>
                  <td data-label="Created by">
                    {token.owner_name || 'Someone'}
                    <span className="pg-sub">{token.owner_email}</span>
                  </td>
                  <td className="pg-mut" data-label="Last used">
                    {token.last_used_at ? formatDateTime(token.last_used_at) : 'Not used yet'}
                  </td>
                  <td className="pg-mut" data-label="Expires">
                    {token.expires_at && new Date(token.expires_at) < new Date() ? (
                      <Badge tone="err">Expired {formatDate(token.expires_at)}</Badge>
                    ) : token.expires_soon && token.expires_at ? (
                      <Badge tone="info">Expires {formatDate(token.expires_at)}</Badge>
                    ) : (
                      when(token.expires_at)
                    )}
                  </td>
                  <td className="pg-act">
                    <Button size="sm" variant="ghost" disabled={revokeAll.isPending} onClick={() => setRevokingOwner(token)}>
                      Revoke all…
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
          {data?.length === 0 && <EmptyState title="Nobody has a token." />}
          {(page > 1 || total === USERS_PAGE_SIZE) && (
            <PrevNext
              label={`Page ${page}`}
              prevDisabled={page <= 1}
              nextDisabled={total < USERS_PAGE_SIZE}
              onPrev={() => void navigate({ search: (s) => ({ ...s, page: page - 1 }) })}
              onNext={() => void navigate({ search: (s) => ({ ...s, page: page + 1 }) })}
            />
          )}
        </div>
      )}
      <Dialog
        open={revokingOwner !== null}
        onOpenChange={(open) => !open && setRevokingOwner(null)}
        size="sm"
        title={`Revoke every token of ${revokingOwner?.owner_name || revokingOwner?.owner_email}?`}
        description="Every token that person made stops working at once, not only this one. This cannot be undone."
        footer={
          <>
            <DialogClose>
              <Button>Cancel</Button>
            </DialogClose>
            <Button
              variant="danger"
              disabled={revokeAll.isPending}
              onClick={() => revokingOwner && revokeAll.mutate(revokingOwner)}
            >
              Revoke all
            </Button>
          </>
        }
      />
    </div>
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

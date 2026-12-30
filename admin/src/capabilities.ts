// The session's `capabilities` are the API's own answer to what the caller may
// do: the role's capabilities narrowed by token scopes and withdrawn
// publishing (auth.User.Has). The admin reads them and never re-derives them
// from the role name.
export type Capability =
  | 'entries:read'
  | 'entries:create'
  | 'entries:edit_own'
  | 'entries:edit_any'
  | 'entries:publish_any'
  | 'entries:publish_own'
  | 'entries:delete_own'
  | 'entries:delete_any'
  | 'media:upload'
  | 'media:manage_any'
  | 'menus:manage'
  | 'terms:manage'
  | 'redirects:manage'
  | 'users:manage'
  | 'settings:manage'
  | 'deploys:manage'
  | 'deploys:run'
  | 'cache:purge_paths'
  | 'integrations:read'
  | 'integrations:manage'
  | 'backups:manage'
  | 'exports:manage'
  | 'imports:manage'
  | 'audit:read'
  | 'comments:moderate'
  | 'tokens:manage_any'
  | 'webhooks:manage';

export type HasCapabilities = { readonly capabilities: readonly string[] };

// auth.CanEditEntry lets edit_any through, and otherwise an owner with
// edit_own, who may edit only drafts when their role cannot publish. The session's
// `edits_own_published` is the server's answer for the non-draft case; the
// admin does not work it out from the capabilities. Callers check ownership
// themselves: this answers for an entry the user owns.
export type HasEditOwn = HasCapabilities & { readonly edits_own_published: boolean };

export function mayEditOwn(who: HasEditOwn, status: string): boolean {
  if (can(who, 'entries:edit_any')) return true;
  return can(who, 'entries:edit_own') && (status === 'draft' || who.edits_own_published);
}

export function can(who: HasCapabilities | null | undefined, capability: Capability): boolean {
  return who?.capabilities.includes(capability) ?? false;
}

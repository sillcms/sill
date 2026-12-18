// The session's `capabilities` are the API's own answer to what the caller may
// do: the role's capabilities narrowed by token scopes and withdrawn
// publishing (auth.User.Has). The admin reads them and never re-derives them
// from the role name.
export type Capability =
  | 'entries:edit_own'
  | 'entries:edit_any'
  | 'entries:publish_any'
  | 'entries:publish_own'
  | 'media:upload'
  | 'menus:manage'
  | 'terms:manage'
  | 'redirects:manage'
  | 'users:manage'
  | 'settings:manage'
  | 'deploys:manage'
  | 'deploys:run'
  | 'cache:purge_paths'
  | 'integrations:read'
  | 'backups:manage'
  | 'exports:manage'
  | 'imports:manage'
  | 'tokens:manage_any'
  | 'webhooks:manage';

export type HasCapabilities = { readonly capabilities: readonly string[] };

// auth.CanEditEntry lets contributors edit only their own drafts; every other
// role may edit its own entries in any state. No capability tells the two
// apart, and only contributors hold neither publishing capability, so that is
// the signal. A user whose publishing was withdrawn is read as a contributor
// here, which hides the action (a 403 is never shown, an action is only missed).
export function mayEditOwn(who: HasCapabilities, status: string): boolean {
  if (!can(who, 'entries:edit_own')) return false;
  return status === 'draft' || can(who, 'entries:publish_own') || can(who, 'entries:publish_any');
}

export function can(who: HasCapabilities | null | undefined, capability: Capability): boolean {
  return who?.capabilities.includes(capability) ?? false;
}

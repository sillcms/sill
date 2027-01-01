package httpapi

// auditRoute is the stable meaning of one admin write route. objectParam
// names the route parameter holding the object's id when it is not id.
type auditRoute struct {
	action        string
	kind          string
	objectID      string
	objectParam   string
	exclude       string
	coalesceDraft bool
}

func audited(action, kind string) auditRoute {
	return auditRoute{action: action, kind: kind, objectParam: "id"}
}

func auditedParam(action, kind, param string) auditRoute {
	route := audited(action, kind)
	route.objectParam = param
	return route
}

// auditedSetting names which of the site's settings a route saves.
func auditedSetting(id string) auditRoute {
	return auditRoute{action: "settings.save", kind: "setting", objectID: id}
}

func unaudited(reason string) auditRoute {
	return auditRoute{exclude: reason}
}

// auditRoutes is deliberately exhaustive: TestAuditRouteTableCoversAdminWrites
// fails when a write route is added without choosing an action or writing the
// reason it stays out. Actions name the operation, not the URL that invoked it.
var auditRoutes = map[string]auditRoute{
	// Sign-in and unauthenticated account flows. Sign-ins themselves stay in
	// login history, and the others have no signed-in actor.
	"POST /api/v1/admin/session":                               unaudited("sign-ins are recorded in login history"),
	"POST /api/v1/admin/session/two-factor":                    unaudited("sign-ins are recorded in login history"),
	"POST /api/v1/admin/password-reset/request":                unaudited("unauthenticated account flow without a signed-in actor"),
	"POST /api/v1/admin/password-reset":                        unaudited("unauthenticated account flow without a signed-in actor"),
	"POST /api/v1/admin/invite/lookup":                         unaudited("unauthenticated invite flow without a signed-in actor"),
	"POST /api/v1/admin/invite/request":                        unaudited("unauthenticated invite flow without a signed-in actor"),
	"POST /api/v1/admin/invite/sso":                            unaudited("unauthenticated invite flow without a signed-in actor"),
	"POST /api/v1/admin/invite/accept":                         unaudited("unauthenticated invite flow without a signed-in actor"),
	"POST /api/v1/admin/email-change/confirm":                  unaudited("unauthenticated email confirmation without a signed-in actor"),
	"POST /api/v1/admin/integrations/email/webhooks/:provider": unaudited("machine callback without a signed-in actor"),

	// Account, security and session writes.
	"POST /api/v1/admin/security/two-factor":                   unaudited("first step of the enrollment; the verification turns it on"),
	"POST /api/v1/admin/security/two-factor/verify":            audited("users.two_factor_enable", "user"),
	"POST /api/v1/admin/security/two-factor/recovery-codes":    audited("users.two_factor_recovery_codes", "user"),
	"POST /api/v1/admin/session/passkey/begin":                 unaudited("transient sign-in challenge; no durable change"),
	"POST /api/v1/admin/session/passkey/finish":                unaudited("sign-ins are recorded in login history"),
	"POST /api/v1/admin/security/passkeys/register/begin":      unaudited("transient passkey registration challenge; the finish writes the credential"),
	"POST /api/v1/admin/security/passkeys/register/finish":     audited("users.passkey_create", "passkey"),
	"POST /api/v1/admin/login-history/alerts/:id/dismiss":      auditedParam("users.sign_in_alert_dismiss", "sign_in_alert", "id"),
	"POST /api/v1/admin/password-check":                        unaudited("password verification only; no durable change"),
	"POST /api/v1/admin/users/:id/impersonate":                 auditedParam("users.impersonate", "user", "id"),
	"POST /api/v1/admin/session/email-change":                  audited("users.email_change", "user"),
	"POST /api/v1/admin/session/email-change/resend":           audited("users.email_change_resend", "user"),
	"PUT /api/v1/admin/session/password":                       audited("users.password", "user"),
	"POST /api/v1/admin/session/proof":                         unaudited("changes nothing; the write it allows is recorded"),
	"POST /api/v1/admin/session/identities":                    unaudited("starts a provider redirect; the callback records the connect"),
	"DELETE /api/v1/admin/session/identities/:id":              auditedParam("users.identity_disconnect", "identity", "id"),
	"PUT /api/v1/admin/security/session-policy":                auditedSetting("session-policy"),
	"PUT /api/v1/admin/security/two-factor-policy":             auditedSetting("two-factor-policy"),
	"PUT /api/v1/admin/security/password-policy":               auditedSetting("password-policy"),
	"PUT /api/v1/admin/security/oidc-policy":                   auditedSetting("oidc-policy"),
	"PUT /api/v1/admin/security/network-access":                audited("network_access.changed", "setting"),
	"POST /api/v1/admin/security/network-access/confirm":       audited("network_access.confirmed", "setting"),
	"POST /api/v1/admin/security/network-access/check":         unaudited("read-only network check"),
	"POST /api/v1/admin/security/network-access/gateway/check": unaudited("read-only gateway check"),
	"PUT /api/v1/admin/session/avatar":                         audited("users.avatar", "user"),
	"PUT /api/v1/admin/me/preferences":                         unaudited("a person's own interface choices, saved often and of no use to anyone else"),
	"PUT /api/v1/admin/me/notification-preferences":            audited("users.notification_preferences", "user"),
	"DELETE /api/v1/admin/security/two-factor":                 audited("users.two_factor_disable", "user"),
	"DELETE /api/v1/admin/security/passkeys/:id":               auditedParam("users.passkey_delete", "passkey", "id"),
	"DELETE /api/v1/admin/session":                             audited("users.sign_out", "session"),
	"DELETE /api/v1/admin/sessions":                            audited("users.sessions_revoke", "session"),
	"DELETE /api/v1/admin/sessions/:id":                        auditedParam("users.session_revoke", "session", "id"),
	"DELETE /api/v1/admin/security/trusted-browsers":           audited("users.trusted_browsers_revoke", "trusted_browser"),
	"DELETE /api/v1/admin/security/trusted-browsers/:id":       auditedParam("users.trusted_browser_revoke", "trusted_browser", "id"),
	"DELETE /api/v1/admin/impersonation":                       audited("users.impersonation_end", "user"),
	"DELETE /api/v1/admin/session/avatar":                      audited("users.avatar_delete", "user"),
	"DELETE /api/v1/admin/session/account":                     audited("users.account_delete", "user"),
	"DELETE /api/v1/admin/session/email-change":                audited("users.email_change_cancel", "user"),
	"PATCH /api/v1/admin/security/passkeys/:id":                auditedParam("users.passkey_rename", "passkey", "id"),
	"PATCH /api/v1/admin/session":                              audited("users.profile", "user"),
	"PATCH /api/v1/admin/me/preferences":                       unaudited("a person's own interface choices, saved often and of no use to anyone else"),

	// Saved entry views.
	"POST /api/v1/admin/entry-views":        audited("views.create", "view"),
	"PUT /api/v1/admin/entry-views/default": audited("views.default", "view"),
	"PUT /api/v1/admin/entry-views/columns": audited("views.columns", "view"),
	"PUT /api/v1/admin/entry-views/:id":     auditedParam("views.save", "view", "id"),
	"DELETE /api/v1/admin/entry-views/:id":  auditedParam("views.delete", "view", "id"),

	// Redirects and 404 bookkeeping.
	"POST /api/v1/admin/redirects":              audited("redirects.create", "redirect"),
	"POST /api/v1/admin/redirects/test":         unaudited("redirect test only; no durable change"),
	"POST /api/v1/admin/redirects/import":       audited("redirects.import", "redirect"),
	"POST /api/v1/admin/redirects/bulk":         audited("redirects.bulk", "redirect"),
	"POST /api/v1/admin/not-found/seen":         audited("redirects.not_found_seen", "not_found"),
	"POST /api/v1/admin/not-found/ignore":       audited("redirects.not_found_ignore", "not_found"),
	"POST /api/v1/admin/not-found/:path/ignore": auditedParam("redirects.not_found_ignore", "not_found", "path"),
	"PUT /api/v1/admin/redirects/:id":           auditedParam("redirects.save", "redirect", "id"),
	"DELETE /api/v1/admin/redirects/:id":        auditedParam("redirects.delete", "redirect", "id"),

	// Entries, drafts, revisions, preview links and live previews.
	"POST /api/v1/admin/entries/:id/revisions/:rev/restore":  auditedParam("entries.restore", "entry", "id"),
	"POST /api/v1/admin/entries/:id/draft/publish":           auditedParam("entries.publish", "entry", "id"),
	"POST /api/v1/admin/entries/:id/draft/schedule":          auditedParam("entries.schedule", "entry", "id"),
	"POST /api/v1/admin/entries/:id/preview-links":           {action: "entries.preview_link_create", kind: "preview_link"},
	"PUT /api/v1/admin/entries/:id/live-preview":             unaudited("unsaved preview state only"),
	"DELETE /api/v1/admin/entries/:id/draft/schedule":        auditedParam("entries.unschedule", "entry", "id"),
	"DELETE /api/v1/admin/entries/:id/draft":                 auditedParam("entries.draft_delete", "entry", "id"),
	"DELETE /api/v1/admin/entries/:id/preview-links/:linkId": auditedParam("entries.preview_link_delete", "preview_link", "linkId"),
	"POST /api/v1/admin/entries":                             audited("entries.create", "entry"),
	"PATCH /api/v1/admin/comments/:id":                       auditedParam("comments.moderate", "comment", "id"),
	"POST /api/v1/admin/comments/bulk":                       audited("comments.bulk", "comment"),
	"POST /api/v1/admin/comments/delete-by-email":            audited("comments.delete_by_email", "comment"),

	"POST /api/v1/admin/entries/bulk":                       audited("entries.bulk", "entry"),
	"POST /api/v1/admin/entries/export":                     unaudited("download only; no durable change"),
	"POST /api/v1/admin/entries/import":                     audited("entries.import", "entry"),
	"POST /api/v1/admin/entries/:id/duplicate":              auditedParam("entries.duplicate", "entry", "id"),
	"POST /api/v1/admin/entries/:id/status":                 auditedParam("entries.status", "entry", "id"),
	"PUT /api/v1/admin/entries/:id":                         auditedParam("entries.save", "entry", "id"),
	"PUT /api/v1/admin/entries/:id/assignees":               auditedParam("entries.assignees", "entry", "id"),
	"DELETE /api/v1/admin/entries/:id/assignees/:userId":    auditedParam("entries.assignee_remove", "entry", "id"),
	"DELETE /api/v1/admin/entries/:id":                      auditedParam("entries.delete", "entry", "id"),
	"POST /api/v1/admin/entries/:id/translation/up-to-date": auditedParam("entries.translation_up_to_date", "entry", "id"),
	"PUT /api/v1/admin/entries/:id/terms":                   auditedParam("entries.terms", "entry", "id"),

	// Media files and folders.
	"POST /api/v1/admin/media":                       audited("media.create", "media"),
	"POST /api/v1/admin/media/uploads":               unaudited("prepares an upload; its completion writes the file"),
	"POST /api/v1/admin/media/uploads/:id/complete":  auditedParam("media.create", "media", "id"),
	"POST /api/v1/admin/media/folders":               audited("media.folder_create", "media_folder"),
	"POST /api/v1/admin/media/move":                  audited("media.move", "media"),
	"PUT /api/v1/admin/media/:id/file":               auditedParam("media.replace", "media", "id"),
	"PUT /api/v1/admin/media/:id/translations/:lang": auditedParam("media.translation", "media", "id"),
	"DELETE /api/v1/admin/media/folders/:id":         auditedParam("media.folder_delete", "media_folder", "id"),
	"DELETE /api/v1/admin/media/:id":                 auditedParam("media.delete", "media", "id"),
	"PATCH /api/v1/admin/media/folders/:id":          auditedParam("media.folder_save", "media_folder", "id"),
	"PATCH /api/v1/admin/media/:id":                  auditedParam("media.save", "media", "id"),

	// Menus, globals and terms.
	"POST /api/v1/admin/menus/:location/:lang":                        {action: "menus.save", kind: "menu"},
	"POST /api/v1/admin/menus/:location/:lang/copy-from/:source_lang": {action: "menus.copy", kind: "menu"},
	"PUT /api/v1/admin/menus/:location/:lang":                         {action: "menus.save", kind: "menu"},
	"DELETE /api/v1/admin/menus/:id":                                  auditedParam("menus.delete", "menu", "id"),
	"POST /api/v1/admin/globals":                                      audited("globals.create", "global"),
	"PUT /api/v1/admin/globals/:id":                                   auditedParam("globals.save", "global", "id"),
	"DELETE /api/v1/admin/globals/:id":                                auditedParam("globals.delete", "global", "id"),
	"POST /api/v1/admin/terms/move":                                   audited("terms.move", "term"),
	"POST /api/v1/admin/terms/bulk-delete":                            audited("terms.bulk_delete", "term"),
	"POST /api/v1/admin/terms/bulk-translate":                         audited("terms.bulk_translate", "term"),
	"POST /api/v1/admin/terms":                                        audited("terms.create", "term"),
	"POST /api/v1/admin/terms/:id/merge":                              auditedParam("terms.merge", "term", "id"),
	"PUT /api/v1/admin/terms/:id":                                     auditedParam("terms.save", "term", "id"),
	"DELETE /api/v1/admin/terms/:id":                                  auditedParam("terms.delete", "term", "id"),

	// Site settings, languages, themes and cache.
	"POST /api/v1/admin/agent-readiness/run": unaudited("diagnostic run only; no durable change"),
	"POST /api/v1/admin/cache/clear":         audited("cache.clear", "cache"),
	"POST /api/v1/admin/cache/purge":         audited("cache.purge", "cache"),
	"POST /api/v1/admin/cache/cdn/test":      unaudited("connection test only; no durable change"),
	"POST /api/v1/admin/languages":           audited("languages.create", "language"),
	"PUT /api/v1/admin/settings":             auditedSetting("site"),
	"PUT /api/v1/admin/themes/preview":       unaudited("theme preview only; no durable change"),
	"PUT /api/v1/admin/cache/cdn":            auditedSetting("cdn"),
	"PATCH /api/v1/admin/languages/:code":    auditedParam("languages.save", "language", "code"),

	// Integrations and email settings.
	// Publishing host credentials and settings.
	"POST /api/v1/admin/integrations/publishing/test":                   audited("publishing.host_test", "publishing_host"),
	"PUT /api/v1/admin/integrations/publishing/connection":              audited("publishing.host_connect", "publishing_host"),
	"POST /api/v1/admin/integrations/publishing/connection/test":        audited("publishing.host_retest", "publishing_host"),
	"PUT /api/v1/admin/integrations/publishing/connection/settings":     audited("publishing.host_settings", "publishing_host"),
	"DELETE /api/v1/admin/integrations/publishing/connection":           audited("publishing.host_disconnect", "publishing_host"),
	"POST /api/v1/admin/integrations/publishing/connection/replace-key": audited("publishing.host_replace_key", "publishing_host"),
	"POST /api/v1/admin/monitoring/test":                                audited("monitoring.test_log", "monitoring"),
	"PUT /api/v1/admin/monitoring/connection":                           audited("monitoring.connection_connect", "monitoring"),
	"PATCH /api/v1/admin/monitoring/connection":                         audited("monitoring.connection_change", "monitoring"),
	"DELETE /api/v1/admin/monitoring/connection":                        audited("monitoring.connection_remove", "monitoring"),

	"POST /api/v1/admin/integrations/email/texts/:key/preview": unaudited("email preview only; no durable change"),
	"POST /api/v1/admin/integrations/email/domain/check":       audited("integrations.email_domain_check", "integration"),
	"POST /api/v1/admin/integrations/email/test":               unaudited("test mail only; no durable change"),
	"PUT /api/v1/admin/integrations/analytics":                 auditedSetting("analytics"),
	"PUT /api/v1/admin/integrations/email":                     auditedSetting("email"),
	"PUT /api/v1/admin/integrations/email/events":              auditedSetting("email-events"),
	"PUT /api/v1/admin/integrations/email/texts/:key":          auditedParam("integrations.email_text_save", "email_text", "key"),
	"DELETE /api/v1/admin/integrations/email/texts/:key":       auditedParam("integrations.email_text_reset", "email_text", "key"),
	"DELETE /api/v1/admin/integrations/email/marks/:id":        auditedParam("integrations.email_mark_delete", "email_mark", "id"),

	// Backups, exports and imports.
	"POST /api/v1/admin/backups":                           audited("backups.create", "backup"),
	"POST /api/v1/admin/backups/drills":                    audited("backups.drill", "backup"),
	"POST /api/v1/admin/backups/:id/restore":               auditedParam("backups.restore", "backup", "id"),
	"DELETE /api/v1/admin/backups/:id":                     auditedParam("backups.delete", "backup", "id"),
	"POST /api/v1/admin/exports":                           audited("exports.create", "export"),
	"POST /api/v1/admin/site-zip":                          audited("site_zip.create", "site_zip"),
	"POST /api/v1/admin/imports/wordpress/wxr":             audited("imports.wordpress_upload", "import"),
	"POST /api/v1/admin/imports/wordpress/runs/:id/import": auditedParam("imports.wordpress", "import", "id"),
	"POST /api/v1/admin/imports/wordpress/runs/:id/retry":  auditedParam("imports.wordpress_retry", "import", "id"),

	// Webhook endpoints and deliveries.
	"POST /api/v1/admin/webhooks":                       audited("webhooks.create", "webhook"),
	"POST /api/v1/admin/webhooks/deliveries/:id/retry":  auditedParam("webhooks.delivery_retry", "webhook_delivery", "id"),
	"POST /api/v1/admin/webhooks/:id/enable":            auditedParam("webhooks.enable", "webhook", "id"),
	"POST /api/v1/admin/webhooks/:id/disable":           auditedParam("webhooks.disable", "webhook", "id"),
	"POST /api/v1/admin/webhooks/:id/rotate-secret":     auditedParam("webhooks.rotate_secret", "webhook", "id"),
	"POST /api/v1/admin/webhooks/:id/test":              {action: "webhooks.test", kind: "webhook_delivery"},
	"PUT /api/v1/admin/webhooks/:id":                    auditedParam("webhooks.save", "webhook", "id"),
	"DELETE /api/v1/admin/webhooks/:id":                 auditedParam("webhooks.delete", "webhook", "id"),
	"DELETE /api/v1/admin/webhooks/:id/previous-secret": auditedParam("webhooks.previous_secret_delete", "webhook", "id"),

	// Releases and editorial review.
	"POST /api/v1/admin/releases":                                      audited("releases.create", "release"),
	"POST /api/v1/admin/releases/:id/entries":                          auditedParam("releases.entry_add", "release", "id"),
	"POST /api/v1/admin/releases/:id/preview":                          {action: "releases.preview_link_create", kind: "preview_link"},
	"POST /api/v1/admin/releases/:id/publish":                          auditedParam("releases.publish", "release", "id"),
	"POST /api/v1/admin/releases/:id/schedule":                         auditedParam("releases.schedule", "release", "id"),
	"POST /api/v1/admin/releases/:id/unschedule":                       auditedParam("releases.unschedule", "release", "id"),
	"PUT /api/v1/admin/releases/:id/entries/:entryId":                  auditedParam("releases.entry_save", "release", "id"),
	"PATCH /api/v1/admin/releases/:id":                                 auditedParam("releases.save", "release", "id"),
	"DELETE /api/v1/admin/releases/:id":                                auditedParam("releases.delete", "release", "id"),
	"DELETE /api/v1/admin/releases/:id/entries/:entryId":               auditedParam("releases.entry_remove", "release", "id"),
	"DELETE /api/v1/admin/releases/:id/preview-links/:linkId":          auditedParam("releases.preview_link_delete", "preview_link", "linkId"),
	"POST /api/v1/admin/entries/:id/review":                            auditedParam("entries.review", "entry", "id"),
	"POST /api/v1/admin/entries/:id/review/approve":                    auditedParam("entries.review_approve", "entry", "id"),
	"POST /api/v1/admin/entries/:id/review/request-changes":            auditedParam("entries.review_request_changes", "entry", "id"),
	"POST /api/v1/admin/entries/:id/review/threads":                    {action: "entries.review_thread_create", kind: "review_thread"},
	"POST /api/v1/admin/entries/:id/review/threads/:threadId/comments": auditedParam("entries.review_comment", "review_thread", "threadId"),
	"POST /api/v1/admin/entries/:id/review/threads/:threadId/resolve":  auditedParam("entries.review_thread_resolve", "review_thread", "threadId"),
	"POST /api/v1/admin/entries/:id/review/threads/:threadId/reopen":   auditedParam("entries.review_thread_reopen", "review_thread", "threadId"),
	"DELETE /api/v1/admin/entries/:id/review":                          auditedParam("entries.review_withdraw", "entry", "id"),

	// Deploys and deploy hooks.
	"POST /api/v1/admin/deploys/:id/retry":      auditedParam("deploys.retry", "deploy", "id"),
	"POST /api/v1/admin/deploys":                audited("deploys.publish", "deploy"),
	"POST /api/v1/admin/deploy-hooks/:name/run": auditedParam("deploy_hooks.run", "deploy_hook", "name"),
	"PATCH /api/v1/admin/deploy-hooks/:name":    auditedParam("deploy_hooks.save", "deploy_hook", "name"),

	// Users, roles, invites and tokens.
	"POST /api/v1/admin/users":                         audited("users.create", "user"),
	"POST /api/v1/admin/users/:id/deactivate":          auditedParam("users.deactivate", "user", "id"),
	"POST /api/v1/admin/users/:id/reactivate":          auditedParam("users.reactivate", "user", "id"),
	"POST /api/v1/admin/users/:id/password-reset":      auditedParam("users.password_reset", "user", "id"),
	"POST /api/v1/admin/users/:id/two-factor-reminder": unaudited("reminder mail only; no durable change"),
	"PUT /api/v1/admin/users/:id/role":                 auditedParam("users.role", "user", "id"),
	"PATCH /api/v1/admin/users/:id":                    auditedParam("users.save", "user", "id"),
	"DELETE /api/v1/admin/users/:id/two-factor":        auditedParam("users.two_factor_reset", "user", "id"),
	"DELETE /api/v1/admin/users/:id":                   auditedParam("users.delete", "user", "id"),
	"DELETE /api/v1/admin/users/:id/tokens":            auditedParam("users.tokens_revoke", "user", "id"),
	"POST /api/v1/admin/roles":                         audited("roles.create", "role"),
	"PUT /api/v1/admin/roles/:key":                     auditedParam("roles.save", "role", "key"),
	"DELETE /api/v1/admin/roles/:key":                  auditedParam("roles.delete", "role", "key"),
	"POST /api/v1/admin/invites":                       audited("invites.create", "invite"),
	"POST /api/v1/admin/invites/:id/resend":            auditedParam("invites.resend", "invite", "id"),
	"POST /api/v1/admin/invites/:id/link":              auditedParam("invites.link", "invite", "id"),
	"DELETE /api/v1/admin/invites/:id":                 auditedParam("invites.delete", "invite", "id"),
	"POST /api/v1/admin/tokens":                        audited("tokens.create", "token"),
	"POST /api/v1/admin/tokens/:id/rotate":             auditedParam("tokens.rotate", "token", "id"),
	"PATCH /api/v1/admin/tokens/:id":                   auditedParam("tokens.rename", "token", "id"),
	"DELETE /api/v1/admin/oauth/grants/:clientID":      auditedParam("tokens.oauth_grant_revoke", "oauth_grant", "clientID"),
	"DELETE /api/v1/admin/tokens/:id":                  auditedParam("tokens.delete", "token", "id"),

	// Operator preferences and notifications.
	"POST /api/v1/admin/setup/dismiss":  audited("settings.setup_dismiss", "setting"),
	"PATCH /api/v1/admin/notifications": unaudited("notification read state only"),
}

func init() {
	route := auditRoutes["PUT /api/v1/admin/entries/:id"]
	route.coalesceDraft = true
	auditRoutes["PUT /api/v1/admin/entries/:id"] = route
}

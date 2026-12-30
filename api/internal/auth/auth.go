// Package auth implements users, WordPress-style capabilities and API tokens.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"

	"gocms/api/internal/db"
)

var (
	ErrInvalidToken = errors.New("invalid token")
	ErrNotFound     = db.NotFound("not found")
	ErrConflict     = db.Conflict("already exists")
)

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

type Role string

const (
	RoleAdministrator Role = "administrator"
	RoleEditor        Role = "editor"
	RoleAuthor        Role = "author"
	RoleContributor   Role = "contributor"
)

type Capability string

const (
	CapEntriesRead        Capability = "entries:read"
	CapEntriesCreate      Capability = "entries:create"
	CapEntriesEditOwn     Capability = "entries:edit_own"
	CapEntriesPublishOwn  Capability = "entries:publish_own"
	CapEntriesDeleteOwn   Capability = "entries:delete_own"
	CapEntriesEditAny     Capability = "entries:edit_any"
	CapEntriesPublishAny  Capability = "entries:publish_any"
	CapEntriesDeleteAny   Capability = "entries:delete_any"
	CapUsersManage        Capability = "users:manage"
	CapTokensManageOwn    Capability = "tokens:manage_own"
	CapTokensManageAny    Capability = "tokens:manage_any"
	CapDeploysManage      Capability = "deploys:manage"
	CapDeploysRun         Capability = "deploys:run"
	CapCachePurgePaths    Capability = "cache:purge_paths"
	CapRedirectsManage    Capability = "redirects:manage"
	CapMediaUpload        Capability = "media:upload"
	CapMediaManageAny     Capability = "media:manage_any"
	CapMenusManage        Capability = "menus:manage"
	CapTermsManage        Capability = "terms:manage"
	CapSettingsManage     Capability = "settings:manage"
	CapWebhooksManage     Capability = "webhooks:manage"
	CapIntegrationsRead   Capability = "integrations:read"
	CapIntegrationsManage Capability = "integrations:manage"
	CapBackupsManage      Capability = "backups:manage"
	CapExportsManage      Capability = "exports:manage"
	CapImportsManage      Capability = "imports:manage"
	CapAuditRead          Capability = "audit:read"
	CapCommentsModerate   Capability = "comments:moderate"
)

// RoleCapabilities follows WordPress' roles: contributors write drafts,
// authors publish their own work, editors publish everyone's work, republish
// the site and clear single cached pages, and administrators also manage users,
// tokens, deploys, webhooks, content exports and backups.
var RoleCapabilities = map[Role]map[Capability]bool{
	RoleContributor: capabilitySet(
		CapEntriesRead,
		CapEntriesCreate,
		CapEntriesEditOwn,
		CapEntriesDeleteOwn,
		CapTokensManageOwn,
		CapPreferencesManageOwn,
	),
	RoleAuthor: capabilitySet(
		CapEntriesRead,
		CapEntriesCreate,
		CapEntriesEditOwn,
		CapEntriesPublishOwn,
		CapEntriesDeleteOwn,
		CapTokensManageOwn,
		CapPreferencesManageOwn,
		CapMediaUpload,
	),
	RoleEditor: capabilitySet(
		CapEntriesRead,
		CapEntriesCreate,
		CapEntriesEditOwn,
		CapEntriesPublishOwn,
		CapEntriesDeleteOwn,
		CapEntriesEditAny,
		CapEntriesPublishAny,
		CapEntriesDeleteAny,
		CapRedirectsManage,
		CapMediaUpload,
		CapMediaManageAny,
		CapMenusManage,
		CapTermsManage,
		CapTokensManageOwn,
		CapPreferencesManageOwn,
		CapIntegrationsRead,
		CapDeploysRun,
		CapCachePurgePaths,
		CapCommentsModerate,
	),
	RoleAdministrator: capabilitySet(
		CapEntriesRead,
		CapEntriesCreate,
		CapEntriesEditOwn,
		CapEntriesPublishOwn,
		CapEntriesDeleteOwn,
		CapEntriesEditAny,
		CapEntriesPublishAny,
		CapEntriesDeleteAny,
		CapUsersManage,
		CapTokensManageOwn,
		CapPreferencesManageOwn,
		CapTokensManageAny,
		CapDeploysManage,
		CapDeploysRun,
		CapCachePurgePaths,
		CapRedirectsManage,
		CapMediaUpload,
		CapMediaManageAny,
		CapMenusManage,
		CapTermsManage,
		CapSettingsManage,
		CapWebhooksManage,
		CapIntegrationsRead,
		CapIntegrationsManage,
		CapBackupsManage,
		CapExportsManage,
		CapImportsManage,
		CapAuditRead,
		CapCommentsModerate,
	),
}

func capabilitySet(caps ...Capability) map[Capability]bool {
	set := make(map[Capability]bool, len(caps))
	for _, c := range caps {
		set[c] = true
	}
	return set
}

// BuiltIn reports whether r is one of the four roles that every site has. Their
// capabilities are in RoleCapabilities; an administrator made any other role.
func (r Role) BuiltIn() bool {
	_, ok := RoleCapabilities[r]
	return ok
}

var roleKeyRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ParseRole reads a role key that somebody typed. It does not know whether the
// site has the role: the store that uses it checks that.
func ParseRole(s string) (Role, error) {
	r := Role(strings.ToLower(strings.TrimSpace(s)))
	if len(r) > 60 || !roleKeyRe.MatchString(string(r)) {
		return "", ValidationError{Msg: "role must be administrator, editor, author, contributor or the key of a custom role", Field: "role"}
	}
	return r, nil
}

func (u *User) Has(c Capability) bool {
	if u == nil {
		return false
	}
	if !u.grant().has(c) {
		return false
	}
	if u.PublishingWithdrawn && u.Role != RoleAdministrator && (c == CapEntriesPublishOwn || c == CapEntriesPublishAny) {
		return false
	}
	return u.Scopes == nil || u.Scopes[c]
}

// EffectiveCapabilities lists, sorted, every capability the user holds: the
// role's, narrowed by a token's scopes and by withdrawn publishing. It is what
// Has answers for each capability.
func (u *User) EffectiveCapabilities() []Capability {
	held := []Capability{}
	for c := range RoleCapabilities[RoleAdministrator] {
		if u.Has(c) {
			held = append(held, c)
		}
	}
	sort.Slice(held, func(i, j int) bool { return held[i] < held[j] })
	return held
}

func ScopeNames() []string {
	scopes := make([]string, 0, len(RoleCapabilities[RoleAdministrator]))
	for capability := range RoleCapabilities[RoleAdministrator] {
		scopes = append(scopes, string(capability))
	}
	sort.Strings(scopes)
	return scopes
}

func ownsEntry(u *User, authorID *uuid.UUID) bool {
	return u != nil && authorID != nil && *authorID == u.ID
}

// CanAccessEntry reports whether the user may see an entry in the admin API.
func CanAccessEntry(u *User, authorID *uuid.UUID) bool {
	if u == nil {
		return false
	}
	return u.Has(CapEntriesEditAny) || ownsEntry(u, authorID)
}

// OwnEntriesOnly is the author filter of the admin entry list, for everything
// that shows entries out of it: callers who may not edit other people's entries
// see only their own.
func OwnEntriesOnly(u *User) *uuid.UUID {
	if u.Has(CapEntriesEditAny) {
		return nil
	}
	return &u.ID
}

// CanEditEntry reports whether the user may change an entry's fields. Someone
// whose role cannot publish, such as a contributor, is limited to their own
// drafts, as in WordPress. Publishing that was withdrawn from one person changes
// nothing here.
func CanEditEntry(u *User, authorID *uuid.UUID, status string) bool {
	if u == nil {
		return false
	}
	if u.Has(CapEntriesEditAny) {
		return true
	}
	if !u.Has(CapEntriesEditOwn) || !ownsEntry(u, authorID) {
		return false
	}
	return u.grant().canPublish() || status == "draft"
}

// EditsOwnPublished reports whether the user may edit their own entry once it
// is no longer a draft: the rule CanEditEntry applies to an entry they own. The
// admin session carries it so the admin need not guess it from the role.
func (u *User) EditsOwnPublished() bool {
	if u == nil {
		return false
	}
	return u.Has(CapEntriesEditAny) || (u.Has(CapEntriesEditOwn) && u.grant().canPublish())
}

func CanPublishEntry(u *User, authorID *uuid.UUID) bool {
	if u == nil {
		return false
	}
	return u.Has(CapEntriesPublishAny) || (u.Has(CapEntriesPublishOwn) && ownsEntry(u, authorID))
}

// CanSaveEntry reports whether the user may change what an entry publishes: its
// fields, publish time, author or terms. scheduled says that the entry goes
// live later without another decision, so changing it also needs the right to
// publish it; content.CheckSaveTx reads it.
func CanSaveEntry(u *User, authorID *uuid.UUID, status string, scheduled bool) bool {
	return CanEditEntry(u, authorID, status) && (!scheduled || CanPublishEntry(u, authorID))
}

// CanPreviewEntry reports whether the user may share a preview of the entry with
// someone who has no account: they can publish it, or wrote it and can edit it.
func CanPreviewEntry(u *User, authorID *uuid.UUID, status string) bool {
	return CanPublishEntry(u, authorID) || (ownsEntry(u, authorID) && CanEditEntry(u, authorID, status))
}

// PreviewLinkOpens reports whether a share link still shows the entry: creator,
// the user who made it, may preview it as it is now. A nil creator is gone or
// deactivated.
func PreviewLinkOpens(creator *User, authorID *uuid.UUID, status string) bool {
	return status != "trash" && CanPreviewEntry(creator, authorID, status)
}

func CanDeleteEntry(u *User, authorID *uuid.UUID, status string) bool {
	if u == nil {
		return false
	}
	if u.Has(CapEntriesDeleteAny) {
		return true
	}
	if !u.Has(CapEntriesDeleteOwn) || !ownsEntry(u, authorID) {
		return false
	}
	return u.grant().canPublish() || status == "draft"
}

// CanSetAuthor reports whether the user may change an entry's author from one to
// the other: they may edit every entry, and the change gives them no right to
// publish or delete it that they did not have.
func CanSetAuthor(u *User, from, to *uuid.UUID) bool {
	// Every role that may delete its own entries may delete its own drafts, and
	// an entry can become a draft later.
	const status = "draft"
	return u.Has(CapEntriesEditAny) &&
		(CanPublishEntry(u, from) || !CanPublishEntry(u, to)) &&
		(CanDeleteEntry(u, from, status) || !CanDeleteEntry(u, to, status))
}

const TokenPrefix = "cms_"

// GenerateToken returns a new plaintext API token. Only its SHA-256 hash may
// be stored; the plaintext is shown to the caller once.
func GenerateToken() (string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return TokenPrefix + hex.EncodeToString(random[:]), nil
}

func HashToken(token string) [32]byte {
	return sha256.Sum256([]byte(token))
}

func validTokenFormat(token string) bool {
	if len(token) != len(TokenPrefix)+64 || !strings.HasPrefix(token, TokenPrefix) {
		return false
	}
	_, err := hex.DecodeString(token[len(TokenPrefix):])
	return err == nil
}

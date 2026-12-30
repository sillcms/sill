package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// The list is written out, so that a capability added to it, or to the
// administrator role, is a decision that somebody makes here too.
func TestCustomRolesCannotHoldWhatOnlyAdministratorsMay(t *testing.T) {
	want := []Capability{
		"entries:read", "entries:create", "entries:edit_own", "entries:publish_own", "entries:delete_own",
		"entries:edit_any", "entries:publish_any", "entries:delete_any", "media:upload", "media:manage_any",
		"menus:manage", "terms:manage", "redirects:manage", "integrations:read", "deploys:run", "cache:purge_paths",
		"comments:moderate", "tokens:manage_own", "preferences:manage_own",
	}
	forbidden := []Capability{
		"users:manage", "tokens:manage_any", "settings:manage", "webhooks:manage", "deploys:manage", "integrations:manage",
		"backups:manage", "exports:manage", "imports:manage", "audit:read",
	}
	var got []Capability
	for _, rc := range CustomRoleCapabilities() {
		got = append(got, rc.Capability)
	}
	if !slices.Equal(got, want) {
		t.Errorf("custom roles may hold %v, want %v", got, want)
	}
	for c := range RoleCapabilities[RoleAdministrator] {
		if slices.Contains(want, c) == slices.Contains(forbidden, c) {
			t.Errorf("%s must be on exactly one of the two lists", c)
		}
	}
	for _, c := range forbidden {
		_, err := RoleInput{Label: "Role", Capabilities: []Capability{c}}.clean()
		if invalid, ok := errors.AsType[ValidationError](err); !ok || invalid.Field != "capabilities" {
			t.Errorf("saving %s = %v, want a ValidationError on capabilities", c, err)
		}
		// One that got into the row in another way counts for nothing.
		var u User
		if err := u.ScanRole().(roleScanner).Scan(`{"role":"desk","capabilities":["` + string(c) + `"]}`); err != nil {
			t.Fatal(err)
		}
		if u.Has(c) {
			t.Errorf("a stored custom role with %s allows it", c)
		}
	}
}

func TestRoleInput(t *testing.T) {
	always := []Capability{CapEntriesRead, CapPreferencesManageOwn, CapTokensManageOwn}
	for _, tc := range []struct {
		name  string
		in    RoleInput
		want  []Capability
		field string
	}{
		{"nothing but what every role holds", RoleInput{Label: " Reader ", Capabilities: []Capability{}}, always, ""},
		{"twice the same", RoleInput{Label: "Menus", Capabilities: []Capability{CapMenusManage, CapMenusManage}}, append([]Capability{CapMenusManage}, always...), ""},
		{"no capabilities sent", RoleInput{Label: "Reader"}, nil, "capabilities"},
		{"unknown capability", RoleInput{Label: "Reader", Capabilities: []Capability{"entries:fly"}}, nil, "capabilities"},
		{"no label", RoleInput{Label: "  ", Capabilities: always}, nil, "label"},
		{"label of 61 characters", RoleInput{Label: strings.Repeat("é", 61), Capabilities: always}, nil, "label"},
		{"label of two lines", RoleInput{Label: "a\nb", Capabilities: always}, nil, "label"},
		{"description of 301 characters", RoleInput{Label: "a", Description: strings.Repeat("é", 301), Capabilities: always}, nil, "description"},
		{"create without edit own", RoleInput{Label: "a", Capabilities: []Capability{CapEntriesCreate}}, nil, "capabilities"},
		{"publish own without edit own", RoleInput{Label: "a", Capabilities: []Capability{CapEntriesPublishOwn}}, nil, "capabilities"},
		{"delete own without edit own", RoleInput{Label: "a", Capabilities: []Capability{CapEntriesDeleteOwn}}, nil, "capabilities"},
		{"edit any without edit own", RoleInput{Label: "a", Capabilities: []Capability{CapEntriesEditAny}}, nil, "capabilities"},
		{"publish any without edit any", RoleInput{Label: "a", Capabilities: []Capability{CapEntriesEditOwn, CapEntriesPublishOwn, CapEntriesPublishAny}}, nil, "capabilities"},
		{"publish any without publish own", RoleInput{Label: "a", Capabilities: []Capability{CapEntriesEditOwn, CapEntriesEditAny, CapEntriesPublishAny}}, nil, "capabilities"},
		{"delete any without delete own", RoleInput{Label: "a", Capabilities: []Capability{CapEntriesEditOwn, CapEntriesEditAny, CapEntriesDeleteAny}}, nil, "capabilities"},
		{"manage media without upload", RoleInput{Label: "a", Capabilities: []Capability{CapMediaManageAny}}, nil, "capabilities"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.clean()
			if tc.field != "" {
				if invalid, ok := errors.AsType[ValidationError](err); !ok || invalid.Field != tc.field {
					t.Fatalf("error = %v, want a ValidationError on %s", err, tc.field)
				}
				return
			}
			if want := slices.Sorted(slices.Values(tc.want)); err != nil || !slices.Equal(got.Capabilities, want) {
				t.Errorf("capabilities = %v, %v; want %v", got.Capabilities, err, want)
			}
		})
	}
}

func TestNewRoleKey(t *testing.T) {
	taken := []string{"editor", "desk", "desk-2"}
	for text, want := range map[string]string{
		"Night desk":                   "night-desk",
		"  --Desk!--  ":                "desk-3",
		"Editor":                       "editor-2",
		"מתרגמים":                      "role",
		strings.Repeat("ab", 40):       strings.Repeat("ab", 25),
		strings.Repeat("a", 49) + " b": strings.Repeat("a", 49),
	} {
		got := newRoleKey(text, taken)
		if got != want {
			t.Errorf("newRoleKey(%q) = %q, want %q", text, got, want)
		}
		if parsed, err := ParseRole(got); err != nil || string(parsed) != got {
			t.Errorf("ParseRole(%q) = %q, %v; want every key to parse", got, parsed, err)
		}
	}
}

// The entry rules as they were while the only role that could not publish was
// the contributor. Has is not copied: it gives the four roles what it gave them.
func oldCanEditEntry(u *User, authorID *uuid.UUID, status string) bool {
	if u.Has(CapEntriesEditAny) {
		return true
	}
	if !u.Has(CapEntriesEditOwn) || !ownsEntry(u, authorID) {
		return false
	}
	return u.Role != RoleContributor || status == "draft"
}

func oldCanDeleteEntry(u *User, authorID *uuid.UUID, status string) bool {
	if u.Has(CapEntriesDeleteAny) {
		return true
	}
	if !u.Has(CapEntriesDeleteOwn) || !ownsEntry(u, authorID) {
		return false
	}
	return u.Role != RoleContributor || status == "draft"
}

func TestEntryRulesOfTheBuiltInRolesStayTheSame(t *testing.T) {
	me, other := uuid.New(), uuid.New()
	scopes := map[string]map[Capability]bool{
		"every scope": nil, "own entries only": capabilitySet(CapEntriesRead, CapEntriesEditOwn, CapEntriesDeleteOwn),
	}
	checked := 0
	for role := range RoleCapabilities {
		for _, withdrawn := range []bool{false, true} {
			for scope, held := range scopes {
				u := &User{ID: me, Role: role, PublishingWithdrawn: withdrawn, Scopes: held}
				wantOwnPublished := u.Has(CapEntriesEditAny) || (u.Has(CapEntriesEditOwn) && u.Role != RoleContributor)
				if got := u.EditsOwnPublished(); got != wantOwnPublished {
					t.Errorf("%s (withdrawn %v, %s): EditsOwnPublished = %v, was %v", role, withdrawn, scope, got, wantOwnPublished)
				}
				for _, status := range []string{"draft", "scheduled", "published", "trash"} {
					for name, author := range map[string]*uuid.UUID{"own": &me, "other": &other, "nobody's": nil} {
						checked++
						if got, want := CanEditEntry(u, author, status), oldCanEditEntry(u, author, status); got != want {
							t.Errorf("%s (withdrawn %v, %s) edits %s %s entry = %v, was %v", role, withdrawn, scope, name, status, got, want)
						}
						if got, want := CanDeleteEntry(u, author, status), oldCanDeleteEntry(u, author, status); got != want {
							t.Errorf("%s (withdrawn %v, %s) deletes %s %s entry = %v, was %v", role, withdrawn, scope, name, status, got, want)
						}
					}
				}
			}
		}
	}
	if checked != 4*2*2*4*3 {
		t.Errorf("checked %d cases, want every combination", checked)
	}
}

func TestEntryRulesOfCustomRoles(t *testing.T) {
	me, other := uuid.New(), uuid.New()
	custom := func(withdrawn bool, held ...Capability) *User {
		return &User{ID: me, Role: "desk", custom: capabilitySet(held...), PublishingWithdrawn: withdrawn}
	}
	drafts := custom(false, CapEntriesRead, CapEntriesEditOwn, CapEntriesDeleteOwn)
	publisher := custom(false, CapEntriesRead, CapEntriesEditOwn, CapEntriesDeleteOwn, CapEntriesPublishOwn)
	withdrawn := custom(true, CapEntriesRead, CapEntriesEditOwn, CapEntriesDeleteOwn, CapEntriesPublishOwn)
	anyone := custom(false, CapEntriesRead, CapEntriesEditOwn, CapEntriesEditAny)
	for _, tc := range []struct {
		name string
		got  bool
		want bool
	}{
		{"a role that cannot publish edits its own draft", CanEditEntry(drafts, &me, "draft"), true},
		{"a role that cannot publish edits its own published entry", CanEditEntry(drafts, &me, "published"), false},
		{"a role that cannot publish deletes its own published entry", CanDeleteEntry(drafts, &me, "published"), false},
		{"a role that cannot publish edits its own once published", drafts.EditsOwnPublished(), false},
		{"a publishing role edits its own published entry", CanEditEntry(publisher, &me, "published"), true},
		{"a publishing role deletes its own published entry", CanDeleteEntry(publisher, &me, "published"), true},
		{"withdrawn publishing leaves the editing of an own published entry", CanEditEntry(withdrawn, &me, "published"), true},
		{"withdrawn publishing takes the right to publish", CanPublishEntry(withdrawn, &me), false},
		{"edit any reaches a colleague's draft", CanEditEntry(anyone, &other, "draft"), true},
		{"edit any does not publish it", CanPublishEntry(anyone, &other), false},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}
}

func logsOf(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &logs
}

func TestARoleWithoutItsCapabilitiesHoldsNothingAndSaysSo(t *testing.T) {
	logs := logsOf(t)
	u := &User{ID: uuid.New(), Role: "desk"}
	if held := u.EffectiveCapabilities(); len(held) != 0 {
		t.Errorf("a role that was not loaded holds %v, want nothing", held)
	}
	if !strings.Contains(logs.String(), "event=auth.role_not_loaded role=desk") {
		t.Errorf("log = %q, want the role that was not loaded", logs)
	}
	if err := u.ScanRole().(roleScanner).Scan(nil); err != nil || u.Role != "" {
		t.Errorf("scanning NULL = %v and role %q, want no role", err, u.Role)
	}
}

func newTestRole(t *testing.T, store *Store, label string, held ...Capability) RoleDetails {
	t.Helper()
	d, err := store.CreateRole(t.Context(), &User{Role: RoleAdministrator}, RoleInput{Label: label, Capabilities: held}, "")
	if err != nil {
		t.Fatalf("create role %s: %v", label, err)
	}
	return d
}

// loaders names every function that builds a User from the database, or declares
// one to fill, by package. TestEveryUserLoaderIsListed fails for one that is
// missing here. Before you add one, load the role with RoleColumn and ScanRole,
// and walk the function in the test that is named for its package.
var loaders = map[string][]string{
	// TestEveryLoaderCarriesTheCustomRole
	"auth": {
		"Profile", "ResolveOAuthToken", "ResolvePendingSecondFactor", "ResolveToken", "UpdateRole", "holdRole", "login",
		"resolveGraceToken", "resolveImpersonation", "scanDirectoryUser", "scanRoleDetails", "scanSessionUser", "scanUser",
		"IssueToken", "updateUserTx", "DeactivateUser", "SearchPeople",
		// TestInviteCanPublishFollowsTheRole
		"lookupInvite", "scanInvite",
	},
	// TestCustomRoleOutsideTheAuthPackage in internal/httpapi
	"content":  {"checkAssigneeTx", "checkAuthor"},
	"previews": {"Open", "list"},
	// TestDigestFollowsACustomRole
	"notifications": {"claimTx"},
}

func TestEveryUserLoaderIsListed(t *testing.T) {
	found := map[string][]string{}
	files := token.NewFileSet()
	err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		isUser := func(e ast.Expr) bool {
			if sel, ok := e.(*ast.SelectorExpr); ok {
				pkg, ok := sel.X.(*ast.Ident)
				return ok && pkg.Name == "auth" && slices.Contains([]string{"User", "DirectoryUser", "Profile"}, sel.Sel.Name)
			}
			name, ok := e.(*ast.Ident)
			return ok && file.Name.Name == "auth" && slices.Contains([]string{"User", "DirectoryUser", "Profile"}, name.Name)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			builds := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.ValueSpec:
					builds = builds || n.Type != nil && isUser(n.Type)
				case *ast.CompositeLit:
					builds = builds || n.Type != nil && isUser(n.Type) && len(n.Elts) > 0
				}
				return true
			})
			if builds {
				found[file.Name.Name] = append(found[file.Name.Name], fn.Name.Name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range slices.Sorted(maps.Keys(found)) {
		want := slices.Sorted(slices.Values(loaders[pkg]))
		if got := slices.Sorted(slices.Values(found[pkg])); !slices.Equal(got, want) {
			t.Errorf("package %s builds a User in %v, listed are %v: a new one must load the role with RoleColumn and be walked in a test", pkg, got, want)
		}
	}
	if len(found) != len(loaders) {
		t.Errorf("packages that build a User = %v, listed are %v", slices.Sorted(maps.Keys(found)), slices.Sorted(maps.Keys(loaders)))
	}
}

func TestEveryLoaderCarriesTheCustomRole(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	configureTestTwoFactor(t, store)
	if err := store.EnableSessionRotation("test-only session secret"); err != nil {
		t.Fatal(err)
	}
	role := newTestRole(t, store, "Desk", CapMenusManage, CapEntriesEditOwn, CapEntriesPublishOwn)
	admin := userWithTestPassword(t, pool, store, "admin@example.test", RoleAdministrator)
	person := userWithTestPassword(t, pool, store, "person@example.test", role.Key)
	logs := logsOf(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	inTx := func(fn func(tx pgx.Tx) (User, error)) (*User, error) {
		u, err := db.InTx(ctx, pool, fn)
		return &u, err
	}
	directoryUser := func(d DirectoryUser, err error) (*User, error) { return &d.User, err }

	for name, load := range map[string]func() (*User, error){
		"CreateUser": func() (*User, error) {
			u, err := store.CreateUser(ctx, "new@example.test", "New", role.Key)
			return &u, err
		},
		"UserByEmail": func() (*User, error) { u, err := store.UserByEmail(ctx, person.Email); return &u, err },
		"ListUsers": func() (*User, error) {
			list, err := store.ListUsers(ctx, 50, 0)
			i := slices.IndexFunc(list, func(u User) bool { return u.ID == person.ID })
			return &list[i], err
		},
		"ActiveUserTx": func() (*User, error) {
			return inTx(func(tx pgx.Tx) (User, error) { u, err := ActiveUserTx(ctx, tx, &person.ID); return *u, err })
		},
		"directoryUser": func() (*User, error) {
			on := true
			return directoryUser(store.UpdateUser(ctx, person.ID, UserChange{CanPublish: &on}))
		},
		"ListDirectory and SearchPeople": func() (*User, error) {
			people, _, err := store.SearchPeople(ctx, UserFilter{Role: string(role.Key), Limit: 10})
			must(err)
			if len(people) == 0 || people[0].Role != role.Key || people[0].RoleName != "Desk" || !people[0].CanEditEntries {
				t.Errorf("people = %+v, want one in the role who can edit entries", people)
			}
			list, _, err := store.ListDirectory(ctx, UserFilter{Q: person.Email, Role: string(role.Key), Limit: 10})
			return &list[0].User, err
		},
		"Profile": func() (*User, error) {
			p, err := store.Profile(ctx, person.ID)
			if p.RoleName != "Desk" || !slices.Contains(p.Capabilities, CapMenusManage) || !p.CanPublish || !p.EditsOwnPublished {
				t.Errorf("profile = %+v, want the role's name and what it allows", p)
			}
			return &p.User, err
		},
		"login": func() (*User, error) {
			res, err := store.Login(ctx, person.Email, keepTestPassword, LoginMetadata{})
			return &res.User, err
		},
		"ResolveSession, its grace token and ActiveSessionUser": func() (*User, error) {
			id := openTestSession(t, pool, person.ID, "verified")
			_, err := pool.Exec(ctx, `UPDATE admin_sessions SET token_created_at = now() - interval '1 hour' WHERE id = $1`, id)
			must(err)
			fresh, sess, err := store.ResolveSession(ctx, testToken(id))
			must(err)
			if sess.RefreshedToken == "" || !fresh.Has(CapMenusManage) {
				t.Errorf("session = %+v for %+v, want a rotated one with the role", sess, fresh)
			}
			active, err := store.ActiveSessionUser(ctx, id)
			must(err)
			if !active.Has(CapMenusManage) {
				t.Errorf("open stream resolves to %+v, want the role", active)
			}
			u, grace, err := store.ResolveSession(ctx, testToken(id))
			if err == nil && !grace.grace {
				t.Error("the old token did not resolve as a grace token")
			}
			return u, err
		},
		"ResolvePendingSecondFactor": func() (*User, error) {
			u, _, err := store.ResolvePendingSecondFactor(ctx, testToken(openTestSession(t, pool, person.ID, "pending_verification")))
			return u, err
		},
		"resolveImpersonation": func() (*User, error) {
			id := openTestSession(t, pool, admin.ID, "verified")
			_, err := store.StartImpersonation(ctx, &admin, id, person.ID, "support")
			must(err)
			return store.ActiveSessionUser(ctx, id)
		},
		"ResolveToken and IssueToken": func() (*User, error) {
			if _, _, err := store.IssueToken(ctx, person.ID, Credential{}, NewToken{Name: "too much", Scopes: []string{string(CapTermsManage)}}); err == nil {
				t.Error("a token got a scope that the role does not have")
			}
			plaintext, _, err := store.IssueToken(ctx, person.ID, Credential{}, NewToken{Name: "t", Scopes: []string{string(CapMenusManage), string(CapEntriesPublishOwn)}})
			must(err)
			u, _, err := store.ResolveToken(ctx, plaintext)
			return u, err
		},
		"ResolveOAuthToken": func() (*User, error) {
			hash := HashToken("access")
			_, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ('roles', 'Roles', '{}') ON CONFLICT DO NOTHING`)
			must(err)
			_, err = pool.Exec(ctx, `INSERT INTO oauth_access_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
				VALUES ($1, $2, $3, 'roles', $4, now() + interval '1 hour')`, hash[:], uuid.New(), person.ID, []string{string(CapMenusManage), string(CapEntriesPublishOwn), string(CapUsersManage)})
			must(err)
			return store.ResolveOAuthToken(ctx, "access")
		},
		"AcceptInvite": func() (*User, error) {
			off := false
			_, link, err := store.CreateInvite(ctx, admin.ID, InviteInput{Email: "invited@example.test", Role: string(role.Key), SendEmail: &off})
			must(err)
			details, err := store.LookupInvite(ctx, link[len(link)-64:])
			if err != nil || details.RoleName != "Desk" {
				t.Errorf("invitation = %+v, %v; want the role's name", details, err)
			}
			store.SetPasswordBreachChecker(noBreaches{})
			u, err := store.AcceptInvite(ctx, AcceptInput{Token: link[len(link)-64:], Name: "Invited", Password: "a long enough passphrase 42"})
			return &u, err
		},
		"holdRole": func() (*User, error) {
			return inTx(func(tx pgx.Tx) (User, error) {
				g, err := holdRole(ctx, tx, role.Key, "role")
				return User{Role: g.role, custom: g.custom}, err
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			u, err := load()
			if err != nil {
				t.Fatal(err)
			}
			if u.Role != role.Key || !u.Has(CapMenusManage) || !u.Has(CapEntriesPublishOwn) {
				t.Errorf("loaded role %q with %v, want %q with its capabilities", u.Role, u.EffectiveCapabilities(), role.Key)
			}
			if u.Has(CapTermsManage) || u.Has(CapUsersManage) {
				t.Errorf("loaded %v, more than the role has", u.EffectiveCapabilities())
			}
		})
	}
	if strings.Contains(logs.String(), "auth.role_not_loaded") {
		t.Errorf("a loader left out the capabilities:\n%s", logs)
	}
}

type noBreaches struct{}

func (noBreaches) Breaches(context.Context, string) (int, error) { return 0, nil }

func TestRoleLifecycle(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	admin := &User{Role: RoleAdministrator}

	created := newTestRole(t, store, "Café Desk", CapMenusManage)
	if created.Key != "cafe-desk" || created.BuiltIn || created.People != 0 {
		t.Errorf("created %+v, want the key cafe-desk and nobody in it", created)
	}
	copied, err := store.CreateRole(ctx, admin, RoleInput{Label: "All but the site"}, RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	if len(copied.Capabilities) != len(customRoleCapabilities) || copied.Description != "" {
		t.Errorf("copy of the administrator = %+v, want all that a custom role may hold and no description of the rest", copied)
	}
	if author, err := store.CreateRole(ctx, admin, RoleInput{Label: "Writer"}, RoleAuthor); err != nil || author.Description == "" {
		t.Errorf("copy of the author = %+v, %v; want its description", author, err)
	} else if _, err := store.DeleteRole(ctx, author.Key, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRole(ctx, admin, RoleInput{Label: "x"}, "nobody"); err == nil {
		t.Error("copied a role that does not exist")
	}
	if _, err := store.CreateRole(ctx, admin, RoleInput{Label: "CAFÉ desk", Capabilities: []Capability{}}, ""); !errors.Is(err, ErrRoleLabelTaken) {
		t.Errorf("second role of the same name = %v, want ErrRoleLabelTaken", err)
	}

	renamed, err := store.UpdateRole(ctx, admin, created.Key, RoleInput{Label: "Night", Capabilities: []Capability{CapTermsManage}, UpdatedAt: &created.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Key != created.Key || renamed.Label != "Night" || slices.Contains(renamed.Capabilities, CapMenusManage) || !renamed.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("saved %+v, want the same key with the new name and capabilities", renamed)
	}
	if _, err := store.UpdateRole(ctx, admin, created.Key, RoleInput{Label: "Day", Capabilities: []Capability{}, UpdatedAt: &created.UpdatedAt}); !errors.Is(err, ErrRoleStale) {
		t.Errorf("save against an old version = %v, want ErrRoleStale", err)
	}
	for _, key := range []Role{RoleAdministrator, RoleEditor, RoleAuthor, RoleContributor} {
		if _, err := store.UpdateRole(ctx, admin, key, RoleInput{Label: "Mine", Capabilities: []Capability{}}); !errors.Is(err, ErrRoleBuiltIn) {
			t.Errorf("change %s = %v, want ErrRoleBuiltIn", key, err)
		}
		if _, err := store.DeleteRole(ctx, key, nil); !errors.Is(err, ErrRoleBuiltIn) {
			t.Errorf("delete %s = %v, want ErrRoleBuiltIn", key, err)
		}
	}

	list, err := store.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var keys []Role
	for _, d := range list {
		keys = append(keys, d.Key)
	}
	if want := []Role{RoleAdministrator, RoleEditor, RoleAuthor, RoleContributor, copied.Key, created.Key}; !slices.Equal(keys, want) {
		t.Errorf("roles = %v, want %v", keys, want)
	}
	for _, d := range list[:4] {
		if !d.BuiltIn || len(d.Capabilities) != len(RoleCapabilities[d.Key]) {
			t.Errorf("built-in role %+v, want its %d capabilities from the code", d, len(RoleCapabilities[d.Key]))
		}
	}

	if _, err := pool.Exec(ctx, `INSERT INTO roles (key, label) SELECT 'filler-' || n, 'Filler ' || n FROM generate_series(1, $1) n`, maxRoles-len(list)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRole(ctx, admin, RoleInput{Label: "One too many", Capabilities: []Capability{}}, ""); err == nil {
		t.Errorf("created role %d, want at most %d", maxRoles+1, maxRoles)
	}
}

// A token that may manage people does not give them more than it may do itself.
func TestATokenCannotGrantWhatItDoesNotHave(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	d := newTestRole(t, store, "Desk", CapMenusManage)
	scoped := &User{Role: RoleAdministrator, Scopes: capabilitySet(CapUsersManage, CapTermsManage)}
	save := func(held ...Capability) error {
		_, err := store.UpdateRole(t.Context(), scoped, d.Key, RoleInput{Label: "Desk", Capabilities: held})
		return err
	}
	if missing, ok := errors.AsType[MissingCapabilityError](save(CapMenusManage, CapRedirectsManage)); !ok || missing.Capability != CapRedirectsManage {
		t.Errorf("a scoped token added redirects:manage: %v", missing)
	}
	if _, err := store.CreateRole(t.Context(), scoped, RoleInput{Label: "Copy"}, RoleEditor); !errors.As(err, new(MissingCapabilityError)) {
		t.Errorf("a scoped token copied the editor: %v", err)
	}
	if err := save(CapMenusManage, CapTermsManage); err != nil {
		t.Errorf("a scoped token added what it has, and kept what the role had: %v", err)
	}
	if err := save(CapEntriesRead); err != nil {
		t.Errorf("a scoped token took capabilities away: %v", err)
	}
}

func TestDeleteRole(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	admin, author := testdb.User(t, pool, "administrator"), testdb.User(t, pool, "author")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	d := newTestRole(t, store, "Desk", CapEntriesEditOwn)
	refused := func(why string) {
		t.Helper()
		if _, err := store.DeleteRole(ctx, d.Key, nil); !errors.Is(err, ErrRoleInUse) || !errors.Is(err, db.ErrConflict) {
			t.Errorf("delete a role %s = %v, want ErrRoleInUse", why, err)
		}
		if _, err := store.GetRole(ctx, d.Key); err != nil {
			t.Errorf("the role %s is gone: %v", why, err)
		}
	}

	person := testdb.User(t, pool, string(d.Key))
	exec(`UPDATE users SET deactivated_at = now() WHERE id = $1`, person)
	refused("that a deactivated person has")
	exec(`DELETE FROM users WHERE id = $1`, person)

	off := false
	inv, _, err := store.CreateInvite(ctx, admin, InviteInput{Email: "new@example.test", Role: string(d.Key), SendEmail: &off})
	if err != nil {
		t.Fatal(err)
	}
	refused("of an open invitation")
	exec(`UPDATE user_invites SET expires_at = now() - interval '1 day'`)
	refused("of an expired invitation, which can be sent again")
	if err := store.RevokeInvite(ctx, inv.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := store.PutOIDCPolicy(ctx, OIDCPolicy{DefaultRole: d.Key}); err != nil {
		t.Fatal(err)
	}
	refused("that single sign-on gives")
	if _, err := store.PutOIDCPolicy(ctx, OIDCPolicy{DefaultRole: RoleContributor}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutTwoFactorPolicy(ctx, TwoFactorPolicyInput{RequiredRoles: []Role{RoleEditor, d.Key}}); err != nil {
		t.Fatal(err)
	}

	if _, err := store.DeleteRole(ctx, d.Key, nil); err != nil {
		t.Fatalf("delete a role that nobody has: %v", err)
	}
	if _, err := store.DeleteRole(ctx, d.Key, nil); !errors.Is(err, ErrRoleNotFound) {
		t.Errorf("delete it again = %v, want ErrRoleNotFound", err)
	}
	var required []string
	var since string
	if err := pool.QueryRow(ctx, `SELECT required_roles, (SELECT string_agg(k, ',') FROM jsonb_object_keys(required_since) k) FROM two_factor_policy`).Scan(&required, &since); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(required, []string{"editor"}) || since != "editor" {
		t.Errorf("two-step sign-in is required for %v since the times of %q, want only the editor", required, since)
	}
	list, _, _, err := store.ListInvites(ctx, 50, 0, "")
	if err != nil || len(list) != 1 || list[0].Role != "" {
		t.Errorf("invitations = %+v, %v; want the revoked one without a role", list, err)
	}

	for name, err := range map[string]error{
		"create a user": func() error { _, err := store.CreateUser(ctx, "x@example.test", "X", d.Key); return err }(),
		"change a user": func() error { _, err := store.UpdateUserRole(ctx, author, d.Key); return err }(),
		"invite": func() error {
			_, _, err := store.CreateInvite(ctx, admin, InviteInput{Email: "y@example.test", Role: string(d.Key), SendEmail: &off})
			return err
		}(),
		"single sign-on": func() error { _, err := store.PutOIDCPolicy(ctx, OIDCPolicy{DefaultRole: d.Key}); return err }(),
		"two-step sign-in": func() error {
			_, err := store.PutTwoFactorPolicy(ctx, TwoFactorPolicyInput{RequiredRoles: []Role{d.Key}})
			return err
		}(),
	} {
		if _, ok := errors.AsType[ValidationError](err); !ok {
			t.Errorf("%s with a deleted role = %v, want a ValidationError", name, err)
		}
	}
	if people, total, err := store.ListDirectory(ctx, UserFilter{Role: string(d.Key), Limit: 10}); err != nil || total != 0 || len(people) != 0 {
		t.Errorf("people with a deleted role = %v, %d, %v; want none", people, total, err)
	}
}

// Whoever gives somebody a role and whoever deletes it wait for each other.
func TestARoleIsNotDeletedWhileSomebodyGetsIt(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	d := newTestRole(t, store, "Desk", CapEntriesEditOwn)
	person := testdb.User(t, pool, "author")

	giving, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = giving.Rollback(ctx) }()
	if _, err := updateUserTx(ctx, giving, person, UserChange{Role: &d.Key}); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { _, err := store.DeleteRole(ctx, d.Key, nil); deleted <- err }()
	waitForRoleLock(t, pool, deleted)
	if err := giving.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; !errors.Is(err, ErrRoleInUse) {
		t.Errorf("delete while somebody gets the role = %v, want ErrRoleInUse", err)
	}

	if _, err := store.UpdateUserRole(ctx, person, RoleAuthor); err != nil {
		t.Fatal(err)
	}
	deleting, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = deleting.Rollback(ctx) }()
	if _, err := deleting.Exec(ctx, `DELETE FROM roles WHERE key = $1`, string(d.Key)); err != nil {
		t.Fatal(err)
	}
	given := make(chan error, 1)
	go func() { _, err := store.UpdateUserRole(ctx, person, d.Key); given <- err }()
	waitForRoleLock(t, pool, given)
	if err := deleting.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-given; !errors.As(err, new(ValidationError)) {
		t.Errorf("give a role while it is deleted = %v, want a ValidationError", err)
	}
}

// A role save deletes a person's app grants in the order of RevokeAllTokens. A
// deactivation that takes them in another order can deadlock with it.
func TestDeactivationTakesAppGrantsInTheOrderOfARoleSave(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	person := testdb.User(t, pool, "author")
	if _, err := pool.Exec(ctx, `WITH c AS (INSERT INTO oauth_clients (client_id, name, redirect_uris)
			VALUES ('order', 'Order', '{http://localhost/cb}') ON CONFLICT (client_id) DO UPDATE SET name = 'Order' RETURNING client_id),
		a AS (INSERT INTO oauth_access_tokens (token_hash, client_id, user_id, scopes, family_id, expires_at)
			SELECT sha256('order-a'), client_id, $1, '{}', gen_random_uuid(), now() + interval '1 hour' FROM c)
		INSERT INTO oauth_refresh_tokens (token_hash, client_id, user_id, scopes, family_id, expires_at)
			SELECT sha256('order-r'), client_id, $1, '{}', gen_random_uuid(), now() + interval '1 hour' FROM c`, person); err != nil {
		t.Fatal(err)
	}
	saving, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = saving.Rollback(ctx) }()
	if _, err := saving.Exec(ctx, `DELETE FROM oauth_access_tokens WHERE user_id = $1`, person); err != nil {
		t.Fatal(err)
	}
	left := make(chan error, 1)
	go func() { _, err := store.DeactivateUser(ctx, person); left <- err }()
	waitForRoleLock(t, pool, left)
	if _, err := saving.Exec(ctx, `DELETE FROM oauth_refresh_tokens WHERE user_id = $1`, person); err != nil {
		t.Errorf("delete the refresh tokens = %v", err)
	}
	if err := saving.Commit(ctx); err != nil {
		t.Errorf("commit = %v", err)
	}
	if err := <-left; err != nil {
		t.Errorf("deactivate = %v", err)
	}
}

func waitForRoleLock(t *testing.T, pool *pgxpool.Pool, done <-chan error) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("finished without waiting: %v", err)
		default:
		}
		var waiting bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
	}
	t.Fatal("nothing waits for the role")
}

// A role that loses publishing stops what its people scheduled, as withdrawing
// it from one of them does.
func TestARoleThatLosesPublishingStopsItsSchedules(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	admin := &User{Role: RoleAdministrator}
	writes := []Capability{CapEntriesCreate, CapEntriesEditOwn, CapEntriesPublishOwn}
	d := newTestRole(t, store, "Desk", append(writes, CapEntriesEditAny, CapEntriesPublishAny)...)
	first, second := testdb.User(t, pool, string(d.Key)), testdb.User(t, pool, string(d.Key))
	author := testdb.User(t, pool, "author")
	entry := func(name string, writer, scheduledBy uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, author_id, scheduled_by, status, title, publish_at)
			VALUES ($1, 'post', $2, 'en', $1, $3, $4, 'scheduled', $2, now() + interval '1 day')`, id, name, writer, scheduledBy); err != nil {
			t.Fatal(err)
		}
		return id
	}
	own, others, authors := entry("own", first, first), entry("others", author, second), entry("authors", author, author)
	want := func(when string, statuses ...string) {
		t.Helper()
		for i, id := range []uuid.UUID{own, others, authors} {
			var got string
			if err := pool.QueryRow(ctx, `SELECT status FROM entries WHERE id = $1`, id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != statuses[i] {
				t.Errorf("%s: entry %d is %s, want %s", when, i+1, got, statuses[i])
			}
		}
	}
	save := func(held ...Capability) {
		t.Helper()
		if _, err := store.UpdateRole(ctx, admin, d.Key, RoleInput{Label: "Desk", Capabilities: held}); err != nil {
			t.Fatal(err)
		}
	}
	save(append(writes, CapEntriesEditAny, CapEntriesPublishAny, CapMenusManage)...)
	want("after another change", "scheduled", "scheduled", "scheduled")
	save(writes...)
	want("without publishing for others", "scheduled", "draft", "scheduled")
	save(CapEntriesCreate, CapEntriesEditOwn)
	want("without publishing", "draft", "draft", "scheduled")
}

// The change of a role and the move of a person to or from it take turns: a
// schedule stands when its person left before the role lost publishing, and
// stops for everyone who has the role by then.
func TestARoleThatLosesPublishingWhileSomebodyMoves(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	for name, tc := range map[string]struct{ from, to Role }{
		"leaves": {"desk", RoleEditor},
		"joins":  {RoleEditor, "desk"},
	} {
		t.Run(name, func(t *testing.T) {
			testdb.Reset(t, pool)
			d := newTestRole(t, store, "Desk", CapEntriesEditOwn, CapEntriesPublishOwn)
			mover := testdb.User(t, pool, string(tc.from))
			// Entries are locked by id, so the change of the role waits for the
			// first one before it locks the mover's.
			ids := []uuid.UUID{uuid.MustParse("00000000-0000-7000-8000-000000000001"), uuid.MustParse("00000000-0000-7000-8000-000000000002")}
			for i, writer := range []uuid.UUID{testdb.User(t, pool, string(d.Key)), mover} {
				if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, author_id, scheduled_by, status, title, publish_at)
					VALUES ($1, 'post', $2, 'en', $1, $3, $3, 'scheduled', $2, now() + interval '1 day')`, ids[i], fmt.Sprint("entry-", i), writer); err != nil {
					t.Fatal(err)
				}
			}
			holding, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holding.Rollback(ctx) }()
			if _, err := holding.Exec(ctx, `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, ids[0]); err != nil {
				t.Fatal(err)
			}
			saved, moved := make(chan error, 1), make(chan error, 1)
			go func() {
				_, err := store.UpdateRole(ctx, &User{Role: RoleAdministrator}, d.Key, RoleInput{Label: "Desk", Capabilities: []Capability{CapEntriesEditOwn}})
				saved <- err
			}()
			waitForRoleLock(t, pool, saved)
			go func() { _, err := store.UpdateUserRole(ctx, mover, tc.to); moved <- err }()
			movedFirst := false
			for deadline := time.Now().Add(10 * time.Second); !movedFirst; time.Sleep(10 * time.Millisecond) {
				var waiting int
				if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting == 2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the move neither ended nor waits")
				}
				select {
				case err := <-moved:
					if err != nil {
						t.Fatal(err)
					}
					movedFirst = true
				default:
				}
			}
			if err := holding.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-saved; err != nil {
				t.Fatal(err)
			}
			if !movedFirst {
				if err := <-moved; err != nil {
					t.Fatal(err)
				}
			}
			want := "draft"
			if movedFirst && tc.to == RoleEditor {
				want = "scheduled"
			}
			var got string
			if err := pool.QueryRow(ctx, `SELECT status FROM entries WHERE id = $1`, ids[1]).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("entry of somebody who %s (before the role changed: %t) is %s, want %s", name, movedFirst, got, want)
			}
		})
	}
}

// An invitation says whether the person can publish in the role as it is now.
func TestInviteCanPublishFollowsTheRole(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	admin := testdb.User(t, pool, "administrator")
	drafts := newTestRole(t, store, "Drafts", CapEntriesEditOwn)
	publishes := newTestRole(t, store, "Publishes", CapEntriesEditOwn, CapEntriesPublishOwn)
	off := false
	links := map[Role]string{}
	for _, role := range []Role{drafts.Key, publishes.Key, RoleContributor, RoleAuthor} {
		_, link, err := store.CreateInvite(ctx, admin, InviteInput{Email: string(role) + "@example.test", Role: string(role), SendEmail: &off})
		if err != nil {
			t.Fatal(err)
		}
		links[role] = link[len(link)-64:]
	}
	want := func(when string, wants map[Role]bool) {
		t.Helper()
		list, _, _, err := store.ListInvites(ctx, 50, 0, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, inv := range list {
			if inv.CanPublish != wants[inv.Role] {
				t.Errorf("%s: the list says can_publish %t for %s", when, inv.CanPublish, inv.Role)
			}
		}
		for role, token := range links {
			if d, err := store.LookupInvite(ctx, token); err != nil || d.CanPublish != wants[role] {
				t.Errorf("%s: the invitation says can_publish %t for %s, %v", when, d.CanPublish, role, err)
			}
		}
	}
	want("sent", map[Role]bool{publishes.Key: true, RoleAuthor: true})
	if _, err := store.UpdateRole(ctx, &User{Role: RoleAdministrator}, publishes.Key, RoleInput{Label: "Publishes", Capabilities: []Capability{CapEntriesEditOwn}}); err != nil {
		t.Fatal(err)
	}
	want("after the role lost publishing", map[Role]bool{RoleAuthor: true})
}

func TestWithdrawnPublishingInACustomRole(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	publishes := newTestRole(t, store, "Publishes", CapEntriesEditOwn, CapEntriesPublishOwn)
	drafts := newTestRole(t, store, "Drafts", CapEntriesEditOwn)
	id := testdb.User(t, pool, string(publishes.Key))
	on, off := true, false
	if u, err := store.UpdateUser(ctx, id, UserChange{CanPublish: &off}); err != nil || u.CanPublish || !u.EditsOwnPublished() {
		t.Errorf("withdrawing publishing = %+v, %v; want it gone and the own published entries kept", u, err)
	}
	if u, err := store.UpdateUser(ctx, id, UserChange{CanPublish: &on}); err != nil || !u.CanPublish {
		t.Errorf("giving publishing back = %+v, %v", u, err)
	}
	if _, err := store.UpdateUser(ctx, id, UserChange{Role: &drafts.Key, CanPublish: &on}); !errors.As(err, new(ValidationError)) {
		t.Errorf("can_publish with a role that cannot publish = %v, want a ValidationError", err)
	}
	admin := testdb.User(t, pool, "administrator")
	if _, _, err := store.CreateInvite(ctx, admin, InviteInput{Email: "a@example.test", Role: string(drafts.Key), CanPublish: &on, SendEmail: &off}); !errors.As(err, new(ValidationError)) {
		t.Errorf("invitation that may publish in a role that cannot = %v, want a ValidationError", err)
	}
}

// Changing to a role without something the old one had ends the app grants, as
// a lower built-in role does.
func TestGrantsEndWithARoleThatHoldsLess(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	menus := newTestRole(t, store, "Menus", CapMenusManage)
	both := newTestRole(t, store, "Both", CapMenusManage, CapTermsManage)
	terms := newTestRole(t, store, "Terms", CapTermsManage)
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ('grants', 'Grants', '{}') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		from, to Role
		want     int
	}{
		{menus.Key, both.Key, 1}, {both.Key, menus.Key, 0}, {menus.Key, terms.Key, 0}, {menus.Key, RoleEditor, 1},
		{RoleContributor, RoleAuthor, 1}, {RoleEditor, RoleAuthor, 0}, {RoleAuthor, RoleContributor, 0}, {RoleAuthor, RoleAdministrator, 1},
	} {
		t.Run(fmt.Sprintf("%s to %s", tc.from, tc.to), func(t *testing.T) {
			id := testdb.User(t, pool, string(tc.from))
			if _, err := pool.Exec(ctx, `INSERT INTO oauth_refresh_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
				VALUES (uuid_send($1), $1, $1, 'grants', '{entries:read}', now() + interval '1 hour')`, id); err != nil {
				t.Fatal(err)
			}
			if _, err := store.UpdateUserRole(ctx, id, tc.to); err != nil {
				t.Fatal(err)
			}
			var got int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM oauth_refresh_tokens WHERE user_id = $1`, id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("%d app grants left, want %d", got, tc.want)
			}
		})
	}
}

// A role that loses something ends the app grants of everyone who has it, and
// they stay ended when it gets it back.
func TestGrantsEndWhenTheirRoleLosesSomething(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := NewStore(pool)
	d := newTestRole(t, store, "Desk", CapMenusManage)
	person, other := testdb.User(t, pool, string(d.Key)), testdb.User(t, pool, "editor")
	if _, err := pool.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ('grants', 'Grants', '{}') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{person, other} {
		if _, err := pool.Exec(ctx, `WITH code AS (
				INSERT INTO oauth_authorization_codes (code_hash, user_id, client_id, redirect_uri, scopes, code_challenge, expires_at)
				VALUES (uuid_send($1), $1, 'grants', 'https://agent.example/', '{menus:manage}', 'x', now() + interval '1 hour')
			), access AS (
				INSERT INTO oauth_access_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
				VALUES (uuid_send($1), $1, $1, 'grants', '{menus:manage}', now() + interval '1 hour')
			) INSERT INTO oauth_refresh_tokens (token_hash, family_id, user_id, client_id, scopes, expires_at)
				VALUES (uuid_send($1), $1, $1, 'grants', '{menus:manage}', now() + interval '1 hour')`, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		name string
		held []Capability
		want int
	}{
		{"gains", []Capability{CapMenusManage, CapTermsManage}, 3},
		{"loses", []Capability{CapTermsManage}, 0},
		{"gets it back", []Capability{CapMenusManage, CapTermsManage}, 0},
	} {
		if _, err := store.UpdateRole(ctx, &User{Role: RoleAdministrator}, d.Key, RoleInput{Label: "Desk", Capabilities: step.held}); err != nil {
			t.Fatal(err)
		}
		for id, want := range map[uuid.UUID]int{person: step.want, other: 3} {
			var got int
			if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM oauth_authorization_codes WHERE user_id = $1)
				+ (SELECT count(*) FROM oauth_access_tokens WHERE user_id = $1) + (SELECT count(*) FROM oauth_refresh_tokens WHERE user_id = $1)`, id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("the role %s: %d codes and tokens left, want %d (in the role: %t)", step.name, got, want, id == person)
			}
		}
	}
}

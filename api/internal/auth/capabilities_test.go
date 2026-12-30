package auth_test

import (
	"slices"
	"testing"

	"gocms/api/internal/auth"
)

// wantCapabilities is each role's capability list written out in full, so
// widening a role in auth.RoleCapabilities fails here with the role and the
// capability named. Change this list in the same commit as the role.
var wantCapabilities = map[auth.Role][]string{
	auth.RoleContributor: {
		"entries:read",
		"entries:create",
		"entries:edit_own",
		"entries:delete_own",
		"tokens:manage_own",
		"preferences:manage_own",
	},
	auth.RoleAuthor: {
		"entries:read",
		"entries:create",
		"entries:edit_own",
		"entries:publish_own",
		"entries:delete_own",
		"tokens:manage_own",
		"preferences:manage_own",
		"media:upload",
	},
	auth.RoleEditor: {
		"entries:read",
		"entries:create",
		"entries:edit_own",
		"entries:publish_own",
		"entries:delete_own",
		"entries:edit_any",
		"entries:publish_any",
		"entries:delete_any",
		"redirects:manage",
		"media:upload",
		"media:manage_any",
		"menus:manage",
		"terms:manage",
		"tokens:manage_own",
		"preferences:manage_own",
		"integrations:read",
		"deploys:run",
		"cache:purge_paths",
		"comments:moderate",
	},
	auth.RoleAdministrator: {
		"entries:read",
		"entries:create",
		"entries:edit_own",
		"entries:publish_own",
		"entries:delete_own",
		"entries:edit_any",
		"entries:publish_any",
		"entries:delete_any",
		"users:manage",
		"tokens:manage_own",
		"preferences:manage_own",
		"tokens:manage_any",
		"deploys:manage",
		"deploys:run",
		"cache:purge_paths",
		"redirects:manage",
		"media:upload",
		"media:manage_any",
		"menus:manage",
		"terms:manage",
		"settings:manage",
		"webhooks:manage",
		"integrations:read",
		"integrations:manage",
		"backups:manage",
		"exports:manage",
		"imports:manage",
		"audit:read",
		"comments:moderate",
	},
}

func TestEachRoleHasExactlyItsCapabilities(t *testing.T) {
	for role := range auth.RoleCapabilities {
		if _, ok := wantCapabilities[role]; !ok {
			t.Errorf("role %s has capabilities but no entry in the expected table", role)
		}
	}
	for role, want := range wantCapabilities {
		t.Run(string(role), func(t *testing.T) {
			got := auth.RoleCapabilities[role]
			if got == nil {
				t.Fatalf("role %s is missing from auth.RoleCapabilities", role)
			}
			for _, name := range want {
				if !got[auth.Capability(name)] {
					t.Errorf("role %s lost capability %s", role, name)
				}
			}
			for capability := range got {
				if !slices.Contains(want, string(capability)) {
					t.Errorf("role %s gained capability %s", role, capability)
				}
			}
		})
	}
}

package auth_test

import (
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func TestRoleCapabilities(t *testing.T) {
	ownerID := uuid.New()

	contributor := &auth.User{ID: ownerID, Role: auth.RoleContributor}
	if !contributor.Has(auth.CapEntriesCreate) || !contributor.Has(auth.CapEntriesEditOwn) {
		t.Fatal("contributor should create and edit own entries")
	}
	if contributor.Has(auth.CapEntriesPublishOwn) || contributor.Has(auth.CapEntriesPublishAny) {
		t.Fatal("contributor must not publish")
	}
	if !auth.CanEditEntry(contributor, &ownerID, "draft") {
		t.Fatal("contributor should edit their own draft")
	}
	if auth.CanEditEntry(contributor, &ownerID, "published") {
		t.Fatal("contributor should not edit their own published entry")
	}

	author := &auth.User{ID: ownerID, Role: auth.RoleAuthor}
	if !auth.CanPublishEntry(author, &ownerID) {
		t.Fatal("author should publish their own entry")
	}
	otherID := uuid.New()
	if auth.CanPublishEntry(author, &otherID) || auth.CanEditEntry(author, &otherID, "draft") {
		t.Fatal("author should not publish or edit another author's entry")
	}

	editor := &auth.User{Role: auth.RoleEditor}
	if !auth.CanEditEntry(editor, &otherID, "published") || !auth.CanPublishEntry(editor, &otherID) {
		t.Fatal("editor should edit and publish any entry")
	}
	if !editor.Has(auth.CapTermsManage) {
		t.Fatal("editor should manage terms")
	}
	if editor.Has(auth.CapUsersManage) || editor.Has(auth.CapDeploysManage) {
		t.Fatal("editor should not manage users or deploys")
	}

	admin := &auth.User{Role: auth.RoleAdministrator}
	for _, capability := range []auth.Capability{
		auth.CapEntriesEditAny,
		auth.CapEntriesPublishAny,
		auth.CapUsersManage,
		auth.CapTokensManageAny,
		auth.CapDeploysManage,
		auth.CapTermsManage,
	} {
		if !admin.Has(capability) {
			t.Fatalf("administrator should have %s", capability)
		}
	}
}

func TestOAuthScopesCannotExpandRole(t *testing.T) {
	u := &auth.User{Role: auth.RoleContributor, Scopes: map[auth.Capability]bool{
		auth.CapEntriesRead: true,
		auth.CapUsersManage: true,
	}}
	if !u.Has(auth.CapEntriesRead) {
		t.Fatal("requested role capability was denied")
	}
	if u.Has(auth.CapUsersManage) {
		t.Fatal("scope expanded the user's role")
	}
	if u.Has(auth.CapEntriesCreate) {
		t.Fatal("unrequested role capability was granted")
	}
}

func TestTokenGenerationAndHashing(t *testing.T) {
	first, err := auth.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	second, err := auth.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first, auth.TokenPrefix) || len(first) != len(auth.TokenPrefix)+64 {
		t.Fatalf("token has wrong shape: %q", first)
	}
	if first == second {
		t.Fatal("generated tokens should be unique")
	}

	want := sha256.Sum256([]byte(first))
	if got := auth.HashToken(first); got != want {
		t.Fatal("HashToken must be SHA-256 of the plaintext token")
	}
	if len(auth.HashToken(first)) != sha256.Size {
		t.Fatal("HashToken must return a SHA-256 digest")
	}
}

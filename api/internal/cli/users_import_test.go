package cli

import (
	"slices"
	"testing"

	"gocms/api/internal/auth"
)

func TestParseWordPressUsers(t *testing.T) {
	data := []byte(`[
		{"user_login":"ada","user_email":"ada@example.test","display_name":"Ada","user_pass":"$P$hash","roles":"author,editor"},
		{"user_login":"bob","user_email":"bob@example.test","display_name":" ","user_pass":"$wp$2y$hash","roles":"contributor"},
		{"user_login":"sub","user_email":"sub@example.test","display_name":"Sub","user_pass":"$P$hash","roles":"subscriber"}
	]`)
	users, unmapped, err := parseWordPressUsers(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := []auth.ImportUser{
		{Email: "ada@example.test", Name: "Ada", Role: auth.RoleEditor, PasswordHash: "$P$hash"},
		{Email: "bob@example.test", Name: "bob", Role: auth.RoleContributor, PasswordHash: "$wp$2y$hash"},
	}
	if !slices.Equal(users, want) {
		t.Fatalf("users = %+v, want %+v", users, want)
	}
	if !slices.Equal(unmapped, []string{"sub@example.test"}) {
		t.Fatalf("unmapped = %v, want [sub@example.test]", unmapped)
	}
}

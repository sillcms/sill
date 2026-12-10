package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestImportUsersReportsPasswordResets(t *testing.T) {
	testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	input := `[{"user_login":"costly","user_email":"costly@example.test","display_name":"Costly","user_pass":"$2a$13$.ni5/F9gtqGfPozaq6a4POmnjUT86NNu6mLhGAcIAXPFaBddD4The","roles":"author"}]` + "\n"
	file := filepath.Join(t.TempDir(), "wp-users.json")
	if err := os.WriteFile(file, []byte(input), 0o600); err != nil {
		t.Fatalf("write import: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"users", "import", file}, &stdout, &stderr); code != 0 {
		t.Fatalf("users import code = %d, stderr %q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "imported 1 users" {
		t.Errorf("stdout = %q, want imported count", stdout.String())
	}
	want := "1 users need a password reset before they can sign in: costly@example.test"
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr.String(), want)
	}
}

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

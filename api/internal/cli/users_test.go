package cli

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"gocms/api/internal/auth"
	"gocms/api/internal/testdb"
)

func TestUserCommandsTakeACustomRole(t *testing.T) {
	pool := testdb.Open(t)
	t.Setenv("DATABASE_URL", os.Getenv("TEST_DATABASE_URL"))
	users := auth.NewStore(pool)
	admin := &auth.User{ID: testdb.User(t, pool, "administrator"), Role: auth.RoleAdministrator}
	if _, err := users.CreateRole(t.Context(), admin, auth.RoleInput{Label: "Reviewer",
		Capabilities: []auth.Capability{auth.CapEntriesEditOwn, auth.CapEntriesEditAny}}, ""); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := createUser([]string{"--email", "ada@example.com", "--name", "Ada", "--role", "reviewer"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	u, err := users.UserByEmail(t.Context(), "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != "reviewer" || !u.Has(auth.CapEntriesEditAny) || u.Has(auth.CapEntriesPublishOwn) {
		t.Errorf("the new user has role %q and capabilities %v, want those of reviewer", u.Role, u.EffectiveCapabilities())
	}

	if err := createUser([]string{"--email", "bo@example.com", "--name", "Bo", "--role", "nobody"}, &out, &out); !errors.As(err, &auth.ValidationError{}) {
		t.Errorf("create with an unknown role = %v, want a validation error", err)
	}
	if _, err := users.UserByEmail(t.Context(), "bo@example.com"); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("after the refusal the user is %v, want ErrNotFound", err)
	}

	out.Reset()
	if err := setUserRole([]string{"ada@example.com", "contributor"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if err := setUserRole([]string{"ada@example.com", "reviewer"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "role: reviewer\n") {
		t.Errorf("set-role printed %q, want the new role", out.String())
	}
	if err := setUserRole([]string{"ada@example.com", "nobody"}, &out, &out); !errors.As(err, &auth.ValidationError{}) {
		t.Errorf("set-role to an unknown role = %v, want a validation error", err)
	}
}

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"gocms/api/internal/auth"
)

// wordPressUser is one row of
// `wp user list --fields=user_login,user_email,display_name,user_pass,roles --format=json`.
type wordPressUser struct {
	Login        string `json:"user_login"`
	Email        string `json:"user_email"`
	DisplayName  string `json:"display_name"`
	PasswordHash string `json:"user_pass"`
	Roles        string `json:"roles"`
}

func importUsersCommand(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill users import", "usage: sill users import <wp-users.json>", stderr)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return errUsage
	}
	data, err := os.ReadFile(flags.Arg(0))
	if err != nil {
		return fmt.Errorf("open import: %w", err)
	}
	users, unmapped, err := parseWordPressUsers(data)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pool, err := openPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	imported, existing, needsPasswordReset, err := auth.NewStore(pool).ImportUsers(ctx, users)
	if err != nil {
		return fmt.Errorf("import users: %w", err)
	}
	if len(unmapped) > 0 {
		if err := writef(stderr, "%d users skipped, with no role Sill has (such as subscriber): %s\n",
			len(unmapped), strings.Join(unmapped, ", ")); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if len(existing) > 0 {
		if err := writef(stderr, "%d users skipped, already in Sill: %s\n",
			len(existing), strings.Join(existing, ", ")); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if len(needsPasswordReset) > 0 {
		if err := writef(stderr, "%d users need a password reset before they can sign in: %s\n",
			len(needsPasswordReset), strings.Join(needsPasswordReset, ", ")); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if err := writef(stdout, "imported %d users\n", imported); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// parseWordPressUsers maps WordPress users to Sill users and returns the
// emails of those whose roles have no Sill equivalent.
func parseWordPressUsers(data []byte) ([]auth.ImportUser, []string, error) {
	var rows []wordPressUser
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, nil, fmt.Errorf("read import: %w", err)
	}
	users := make([]auth.ImportUser, 0, len(rows))
	var unmapped []string
	for _, row := range rows {
		role, ok := highestRole(row.Roles)
		if !ok {
			unmapped = append(unmapped, row.Email)
			continue
		}
		name := row.DisplayName
		if strings.TrimSpace(name) == "" {
			name = row.Login
		}
		users = append(users, auth.ImportUser{Email: row.Email, Name: name, Role: role, PasswordHash: row.PasswordHash})
	}
	return users, unmapped, nil
}

// highestRole picks the most capable Sill role among a user's comma-separated
// WordPress roles, since WordPress grants the union of their capabilities.
func highestRole(roles string) (auth.Role, bool) {
	for _, role := range []auth.Role{auth.RoleAdministrator, auth.RoleEditor, auth.RoleAuthor, auth.RoleContributor} {
		for name := range strings.SplitSeq(roles, ",") {
			if strings.TrimSpace(name) == string(role) {
				return role, true
			}
		}
	}
	return "", false
}

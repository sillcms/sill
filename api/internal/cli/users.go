package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"gocms/api/internal/auth"
	"gocms/api/internal/config"
)

// resetLink prints a one-time password reset link, the way to give a person
// their first password until the CMS can send mail.
func resetLink(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill user reset-link", "usage: sill user reset-link [--admin-url <url>] <email>", stderr)
	adminURL := flags.String("admin-url", envOr("ADMIN_URL", "http://localhost:5173"), "base URL of the admin app")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return errUsage
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := openPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	token, u, err := auth.NewStore(pool).CreateResetToken(ctx, flags.Arg(0))
	if errors.Is(err, auth.ErrNotFound) {
		return fmt.Errorf("reset link: no user with email %s", flags.Arg(0))
	}
	if err != nil {
		return fmt.Errorf("reset link: %w", err)
	}
	// The token rides in the fragment so it never reaches server logs or a Referer header.
	if err := writef(stdout, "user_id: %s\nemail: %s\nreset_link: %s/reset-password#token=%s\n",
		u.ID, u.Email, strings.TrimRight(*adminURL, "/"), token); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	if err := writef(stdout, "The link works once and expires in %s.\n", auth.ResetTokenLifetime); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// resetTwoFactor is the way back in for an administrator who lost their
// authenticator and recovery codes, or their only passkey, and has no other
// administrator to ask.
func resetTwoFactor(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill user reset-two-factor", "usage: sill user reset-two-factor <email>", stderr)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return errUsage
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := openPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	users := auth.NewStore(pool)
	passkeys, rpID, origins, err := config.LoadPasskeyConfig()
	if err != nil {
		return err
	}
	if passkeys {
		if err := users.ConfigurePasskeys(rpID, origins); err != nil {
			return err
		}
	}
	u, err := users.UserByEmail(ctx, flags.Arg(0))
	if err != nil {
		return fmt.Errorf("find user: %w", err)
	}
	if err := users.ResetTwoFactor(ctx, u.ID); err != nil {
		return fmt.Errorf("reset two-step verification: %w", err)
	}
	if err := writef(stdout, "user_id: %s\nemail: %s\ntwo_step_verification: removed\n", u.ID, u.Email); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func createUser(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill user create", "usage: sill user create --email <email> --name <name> --role <administrator|editor|author|contributor|key of a custom role>", stderr)
	email := flags.String("email", "", "user email")
	name := flags.String("name", "", "display name")
	roleName := flags.String("role", "", "administrator, editor, author, contributor or the key of a custom role")
	if err := parseFlags(flags, args); err != nil {
		return err
	}

	role, roleErr := auth.ParseRole(*roleName)
	if *email == "" || *name == "" || *roleName == "" || flags.NArg() != 0 {
		flags.Usage()
		return errUsage
	}
	if roleErr != nil {
		return fmt.Errorf("user: %w", roleErr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := openPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	users := auth.NewStore(pool)
	u, err := users.CreateUser(ctx, *email, *name, role)
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	plaintext, _, err := users.CreateToken(ctx, u.ID, "bootstrap", nil)
	if err != nil {
		return fmt.Errorf("create token: %w", err)
	}
	if err := writef(stdout, "user_id: %s\nemail: %s\ntoken: %s\n", u.ID, u.Email, plaintext); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	if err := writef(stdout, "Store this token now; it will not be shown again.\n"); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

func listUsers(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill users list", "usage: sill users list", stderr)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return errUsage
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := openPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	users := auth.NewStore(pool)
	out := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	if err := writef(out, "ID\tEMAIL\tNAME\tROLE\tCREATED_AT\n"); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	for offset := 0; ; {
		batch, err := users.ListUsers(ctx, 100, offset)
		if err != nil {
			return fmt.Errorf("list users: %w", err)
		}
		for _, u := range batch {
			if err := writef(out, "%s\t%s\t%s\t%s\t%s\n", u.ID, u.Email, u.Name, u.Role, u.CreatedAt.Format(time.RFC3339)); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
		}
		offset += len(batch)
		if len(batch) < 100 {
			break
		}
	}
	return out.Flush()
}

func setUserRole(args []string, stdout, stderr io.Writer) error {
	flags := newFlagSet("sill user set-role", "usage: sill user set-role <email> <administrator|editor|author|contributor|key of a custom role>", stderr)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 2 {
		flags.Usage()
		return errUsage
	}
	role, err := auth.ParseRole(flags.Arg(1))
	if err != nil {
		return fmt.Errorf("user: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := openPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	users := auth.NewStore(pool)
	u, err := users.UserByEmail(ctx, flags.Arg(0))
	if err != nil {
		return fmt.Errorf("find user: %w", err)
	}
	u, err = users.UpdateUserRole(ctx, u.ID, role)
	if err != nil {
		return fmt.Errorf("set role: %w", err)
	}
	if err := writef(stdout, "user_id: %s\nemail: %s\nrole: %s\n", u.ID, u.Email, u.Role); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

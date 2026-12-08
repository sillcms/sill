// Command cms is the CMS operations CLI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

func main() {
	_ = godotenv.Load("../.env")
	_ = godotenv.Load(".env")
	if len(os.Args) >= 3 && os.Args[1] == "user" && os.Args[2] == "create" {
		createUser(os.Args[3:])
		return
	}
	if len(os.Args) >= 3 && os.Args[1] == "user" && os.Args[2] == "reset-link" {
		resetLink(os.Args[3:])
		return
	}
	fmt.Fprintln(os.Stderr, "usage: cms user create --email <email> --name <name> --role <administrator|editor|author|contributor>")
	fmt.Fprintln(os.Stderr, "       cms user reset-link [--admin-url <url>] <email>")
	os.Exit(2)
}

func openPool(ctx context.Context) *pgxpool.Pool {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required")
	}
	pool, err := db.Open(ctx, databaseURL)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		pool.Close()
		log.Fatalf("migrate: %v", err)
	}
	return pool
}

// resetLink prints a one-time password reset link, the way to give a person
// their first password until the CMS can send mail.
func resetLink(args []string) {
	flags := flag.NewFlagSet("cms user reset-link", flag.ExitOnError)
	adminURL := flags.String("admin-url", envOr("ADMIN_URL", "http://localhost:5173"), "base URL of the admin app")
	_ = flags.Parse(args)
	if flags.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: cms user reset-link [--admin-url <url>] <email>")
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool := openPool(ctx)
	defer pool.Close()

	token, u, err := auth.NewStore(pool).CreateResetToken(ctx, flags.Arg(0))
	if errors.Is(err, auth.ErrNotFound) {
		log.Fatalf("reset link: no user with email %s", flags.Arg(0))
	}
	if err != nil {
		log.Fatalf("reset link: %v", err)
	}
	// The token rides in the fragment so it never reaches server logs or a Referer header.
	fmt.Printf("user_id: %s\nemail: %s\nreset_link: %s/reset-password#token=%s\n",
		u.ID, u.Email, strings.TrimRight(*adminURL, "/"), token)
	fmt.Printf("The link works once and expires in %s.\n", auth.ResetTokenLifetime)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func createUser(args []string) {
	flags := flag.NewFlagSet("cms user create", flag.ExitOnError)
	email := flags.String("email", "", "user email")
	name := flags.String("name", "", "display name")
	roleName := flags.String("role", "", "administrator, editor, author or contributor")
	_ = flags.Parse(args)

	role, err := auth.ParseRole(*roleName)
	if *email == "" || *name == "" || *roleName == "" {
		flags.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatalf("user: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool := openPool(ctx)
	defer pool.Close()

	users := auth.NewStore(pool)
	u, err := users.CreateUser(ctx, *email, *name, role)
	if err != nil {
		log.Fatalf("create user: %v", err)
	}
	plaintext, _, err := users.CreateToken(ctx, u.ID, "bootstrap", nil)
	if err != nil {
		log.Fatalf("create token: %v", err)
	}
	fmt.Printf("user_id: %s\nemail: %s\ntoken: %s\n", u.ID, u.Email, plaintext)
	fmt.Println("Store this token now; it will not be shown again.")
}

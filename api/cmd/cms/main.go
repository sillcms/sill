// Command cms is the CMS operations CLI.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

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
	fmt.Fprintln(os.Stderr, "usage: cms user create --email <email> --name <name> --role <administrator|editor|author|contributor>")
	os.Exit(2)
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
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, databaseURL)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		log.Fatalf("migrate: %v", err)
	}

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

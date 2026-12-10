// Command cms is the old name of the sill CLI, kept for one release.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/joho/godotenv"

	"gocms/api/internal/cli"
)

func main() {
	_ = godotenv.Load("../.env")
	_ = godotenv.Load(".env")
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	_, _ = fmt.Fprintln(stderr, "cms: this command is now called sill (go run ./cmd/sill); the cms name will be removed in the next release")
	return cli.Run(args, stdout, stderr)
}

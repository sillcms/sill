// Command sill is the Sill operations CLI.
package main

import (
	"os"

	"github.com/joho/godotenv"

	"gocms/api/internal/cli"
)

func main() {
	_ = godotenv.Load("../.env")
	_ = godotenv.Load(".env")
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}

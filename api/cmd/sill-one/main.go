// Command sill-one supervises the single-container Sill image.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"gocms/api/internal/one"
	"gocms/api/internal/oneadmin"
	"gocms/api/internal/sitecache"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "admin-listener" {
		os.Exit(runAdminListener())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(one.RunContainer(ctx, one.ContainerLayout{
		DataDir:           "/data",
		WebDir:            "/opt/sill/web",
		AdminDir:          "/opt/sill/admin",
		PostgreSQLBinDir:  "/usr/lib/postgresql/17/bin",
		BunPath:           "/usr/local/bin/bun",
		NodePath:          "/usr/local/bin/node",
		ServerPath:        "/usr/local/bin/sill-server",
		SupervisorPath:    "/usr/local/bin/sill-one",
		RendererStartPath: "/opt/sill/web/start-one.mjs",
	}, os.Environ(), os.Stdout, os.Stderr))
}

func runAdminListener() int {
	root := os.Getenv("ONE_ADMIN_ROOT")
	if root == "" {
		_, _ = fmt.Fprintln(os.Stderr, "sill-one admin-listener: ONE_ADMIN_ROOT is required")
		return 2
	}
	apiOrigin := os.Getenv("ONE_API_ORIGIN")
	if apiOrigin == "" {
		apiOrigin = "http://127.0.0.1:8795"
	}
	trustedProxies, err := operatorTrustedProxies(os.Getenv("ONE_OPERATOR_TRUSTED_PROXIES"))
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "sill-one admin-listener: trusted proxies: %v\n", err)
		return 2
	}
	server := &http.Server{
		Addr:              ":8090",
		Handler:           oneadmin.NewHandler(oneadmin.Config{Root: root, APIOrigin: apiOrigin, SiteOrigin: os.Getenv("ONE_SITE_ORIGIN"), TrustedProxies: trustedProxies}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listening := make(chan error, 1)
	go func() {
		listening <- server.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := server.Shutdown(shutdownCtx)
		cancel()
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "sill-one admin-listener: shutdown: %v\n", err)
			return 1
		}
		return 0
	case err := <-listening:
		if errors.Is(err, http.ErrServerClosed) {
			return 0
		}
		_, _ = fmt.Fprintf(os.Stderr, "sill-one admin-listener: %v\n", err)
		return 1
	}
}

func operatorTrustedProxies(value string) ([]*net.IPNet, error) {
	if value == "" {
		return nil, nil
	}
	parts := strings.Split(value, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return sitecache.ParseTrustedProxies(parts)
}

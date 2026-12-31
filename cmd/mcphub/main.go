// Command mcphub runs the registry, the gateway and the dashboard.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jana-han/MCPHub-MCP-Server-Registry/dashboard"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/api"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/gateway"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/store"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/upstream"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/version"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("mcphub", version.String())
		return
	}
	if len(os.Args) > 1 {
		fmt.Fprintln(os.Stderr, "usage: mcphub [--version]; it is configured with MCPHUB_* environment variables")
		os.Exit(2)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mcphub:", err)
		os.Exit(1)
	}
}

func run() error {
	adminToken := os.Getenv("MCPHUB_ADMIN_TOKEN")
	if len(adminToken) < 16 {
		return errors.New("MCPHUB_ADMIN_TOKEN must be at least 16 characters (openssl rand -hex 32)")
	}
	callTimeout, err := duration("MCPHUB_CALL_TIMEOUT", time.Minute)
	if err != nil {
		return err
	}
	interval, err := duration("MCPHUB_HEALTH_INTERVAL", time.Minute)
	if err != nil {
		return err
	}
	retention, err := duration("MCPHUB_LOG_RETENTION", 30*24*time.Hour)
	if err != nil {
		return err
	}
	approvalTTL, err := duration("MCPHUB_APPROVAL_TTL", time.Hour)
	if err != nil {
		return err
	}
	st, err := store.Open(env("MCPHUB_DB", "mcphub.db"), os.Getenv("MCPHUB_SECRET_KEY"))
	if err != nil {
		return err
	}
	defer st.Close()
	pool := upstream.NewPool(st)
	defer pool.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		pool.Monitor(ctx, interval, retention)
	}()

	srv := &http.Server{Addr: env("MCPHUB_ADDR", "127.0.0.1:8080"), Handler: handler(st, pool, adminToken, callTimeout, approvalTTL), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", srv.Addr, "version", version.String())
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	// Let calls in flight finish, so their outcome is known and logged.
	shutdown, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	err = srv.Shutdown(shutdown)
	<-monitorDone
	return err
}

func handler(st *store.Store, pool *upstream.Pool, adminToken string, callTimeout, approvalTTL time.Duration) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", gateway.Handler(st, pool, callTimeout, approvalTTL))
	mux.Handle("/api/", api.Handler(st, pool, adminToken, approvalTTL))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.Handle("/", dashboard.Handler())
	return mux
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func duration(name string, fallback time.Duration) (time.Duration, error) {
	v := os.Getenv(name)
	if v == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration such as 30s or 5m", name)
	}
	return d, nil
}

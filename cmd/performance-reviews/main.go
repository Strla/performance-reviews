// Command performance-reviews runs the performance-reviews server and its maintenance commands.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/strla/performance-reviews/internal/config"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/httpserver"
	"github.com/strla/performance-reviews/web"
)

const usage = `Usage: performance-reviews <command>

Commands:
  serve        serve the app as the app_api role (DATABASE_URL); migrations must have run
  migrate      run database migrations as the app_owner role (DATABASE_OWNER_URL) and exit
  healthcheck  exit 0 when the running server reports healthy
`

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := run(os.Args[1:], logger); err != nil {
		logger.Error("command failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string, logger *slog.Logger) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("missing command")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	cfg := config.Load()

	switch args[0] {
	case "serve":
		return serve(ctx, cfg, logger)
	case "migrate":
		return migrate(ctx, cfg, logger)
	case "healthcheck":
		return healthcheck(ctx, cfg)
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func serve(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is not set")
	}

	pool, err := database.OpenRequestPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := database.CheckRequestRole(ctx, pool); err != nil {
		return err
	}

	if err := database.CheckMigrated(ctx, pool); err != nil {
		return err
	}

	frontend, err := web.Dist()
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           httpserver.New(pool, frontend, logger),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.ListenAddr)
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	logger.Info("shutting down")
	return server.Shutdown(shutdownCtx)
}

func migrate(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	if cfg.DatabaseOwnerURL == "" {
		return errors.New("DATABASE_OWNER_URL is not set")
	}

	pool, err := database.OpenOwnerPool(ctx, cfg.DatabaseOwnerURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := database.CheckOwnerRole(ctx, pool); err != nil {
		return err
	}

	if err := database.Migrate(ctx, pool); err != nil {
		return err
	}

	logger.Info("database is up to date")
	return nil
}

func healthcheck(ctx context.Context, cfg config.Config) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	url := "http://" + localAddress(cfg.ListenAddr) + httpserver.HealthPath
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}

	_, copyErr := io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned %s", response.Status)
	}

	return errors.Join(copyErr, closeErr)
}

func localAddress(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return listenAddr
	}

	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}

	return net.JoinHostPort(host, port)
}

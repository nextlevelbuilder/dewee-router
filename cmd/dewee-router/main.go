// Command dewee-router runs the thin standalone HTTP server distribution of
// Dewee Router OSS using the exact same embeddable Go core.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nextlevelbuilder/dewee-router/server"
)

func main() {
	var (
		configPath     string
		listenOverride string
		validateOnly   bool
	)
	flag.StringVar(&configPath, "config", os.Getenv("DEWEE_ROUTER_CONFIG"), "Path to JSON router config file (or DEWEE_ROUTER_CONFIG)")
	flag.StringVar(&listenOverride, "listen", "", "Override listen address (default from config or 127.0.0.1:8080)")
	flag.BoolVar(&validateOnly, "validate-config", false, "Validate config and exit without starting server")
	flag.Parse()

	if configPath == "" {
		fmt.Fprintln(os.Stderr, "error: --config or DEWEE_ROUTER_CONFIG is required")
		os.Exit(2)
	}

	cfg, err := server.LoadConfigFile(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if listenOverride != "" {
		cfg.ListenAddr = listenOverride
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "config validation failed: %v\n", err)
		os.Exit(1)
	}
	if validateOnly {
		fmt.Printf("config valid (listen=%s routes=%d privacy_mode=%s)\n", cfg.ListenAddr, len(cfg.Routes), cfg.PrivacyMode)
		return
	}

	srv, err := server.New(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "server init failed: %v\n", err)
		os.Exit(1)
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	slog.Info("dewee-router standalone listening",
		"addr", cfg.ListenAddr,
		"routes", len(cfg.Routes),
		"privacy_mode", cfg.PrivacyMode,
		"cache_enabled", cfg.CacheEnabled,
	)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"reader-tool/internal/api"
	"reader-tool/internal/config"
	"reader-tool/internal/library"
	"reader-tool/internal/source"
	"reader-tool/internal/store"
)

func main() {
	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: config.ParseLogLevel(cfg.LogLevel),
	}))
	cfg.WarnIfNonLoopback(logger)

	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		logger.Error("create data dir failed", "dir", cfg.DataDir, "err", err)
		os.Exit(1)
	}

	dbPath := filepath.Join(cfg.DataDir, "reader.db")
	st, err := store.Open(dbPath)
	if err != nil {
		logger.Error("open database failed", "path", dbPath, "err", err)
		os.Exit(1)
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Sync CLI / config library roots + fnOS authorized share paths into database.
	for _, dir := range cfg.LibraryDirs {
		if _, err := st.EnsureLibraryRoot(ctx, filepath.Base(dir), dir); err != nil {
			logger.Warn("ensure library root failed", "dir", dir, "err", err)
		}
	}
	for _, dir := range cfg.SharePaths {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			name := filepath.Base(dir)
			if name == "" || name == "." {
				name = "fnOS 共享书库"
			}
			if _, err := st.EnsureLibraryRoot(ctx, name, dir); err != nil {
				logger.Warn("ensure share library root failed", "dir", dir, "err", err)
			}
		}
	}

	// Re-analyze stored book sources so newly supported sandboxed JS sources unlock automatically.
	if existingSources, err := st.ListBookSources(ctx, false); err == nil {
		unlocked := 0
		for _, item := range existingSources {
			var bs source.BookSource
			if err := json.Unmarshal([]byte(item.RawJSON), &bs); err != nil {
				continue
			}
			sup, reasons := source.AnalyzeSupport(bs)
			if sup && !item.Supported {
				unlocked++
			}
			if sup != item.Supported || strings.Join(reasons, ",") != strings.Join(item.UnsupportedReasons, ",") {
				_ = st.UpdateBookSourceSupport(ctx, item.ID, sup, reasons)
			}
		}
		if unlocked > 0 {
			logger.Info("reanalyzed book sources", "total", len(existingSources), "newly_supported", unlocked)
		}
	}

	scanner := library.NewScanner(st, filepath.Join(cfg.DataDir, "covers"), logger)
	engine := source.NewEngine(cfg.AllowNonStandardPorts, cfg.MaxHTMLBytes)

	srv, err := api.NewServer(cfg, st, scanner, engine, logger)
	if err != nil {
		logger.Error("init server failed", "err", err)
		os.Exit(1)
	}
	rootHandler := srv.Handler()

	// Async initial scan so HTTP server accepts requests immediately.
	go func() {
		if status, err := scanner.ScanAll(ctx); err != nil {
			logger.Warn("initial scan completed with error", "err", err)
		} else {
			logger.Info("initial scan finished",
				"total", status.TotalFiles, "added", status.Added, "updated", status.Updated,
				"skipped", status.Skipped, "relocated", status.Relocated, "missing", status.Missing)
		}
	}()

	// Optional periodic scan ticker.
	if cfg.ScanIntervalMinutes > 0 {
		go func() {
			ticker := time.NewTicker(time.Duration(cfg.ScanIntervalMinutes) * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					_, _ = scanner.ScanAll(ctx)
				}
			}
		}()
	}

	var servers []*http.Server
	var socketCleanup string
	errCh := make(chan error, 2)

	if cfg.SocketPath != "" {
		ln, err := listenUnix(cfg.SocketPath)
		if err != nil {
			logger.Error("open gateway unix socket failed", "socket", cfg.SocketPath, "err", err)
			os.Exit(1)
		}
		socketCleanup = cfg.SocketPath
		gwServer := &http.Server{
			Handler:           api.GatewayHandler(cfg.GatewayPrefix, rootHandler),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       60 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		servers = append(servers, gwServer)
		go func() {
			logger.Info("reader-tool gateway listening", "socket", cfg.SocketPath, "prefix", cfg.GatewayPrefix)
			if err := gwServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	if !strings.EqualFold(cfg.Addr, "off") {
		httpServer := &http.Server{
			Addr:              cfg.Addr,
			Handler:           api.DirectHandler(rootHandler),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       60 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		servers = append(servers, httpServer)
		go func() {
			logger.Info("reader-tool listening", "addr", cfg.Addr, "data_dir", cfg.DataDir, "cf_access_jwt", cfg.CFAccessTeam != "")
			if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	if len(servers) == 0 {
		logger.Error("no listener configured; set READER_ADDR and/or READER_SOCKET")
		os.Exit(1)
	}

	select {
	case err := <-errCh:
		logger.Error("server error", "err", err)
	case <-ctx.Done():
		logger.Info("shutting down gracefully")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdownCtx)
	}
	if socketCleanup != "" {
		_ = os.Remove(socketCleanup)
	}
}

func listenUnix(sockPath string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Stat(sockPath); err == nil {
		_ = os.Remove(sockPath)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	// Match fnOS unified-gateway convention so nginx/gateway process can connect.
	_ = os.Chmod(sockPath, 0o777)
	return ln, nil
}

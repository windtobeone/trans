package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"trans/internal/auth"
	"trans/internal/config"
	"trans/internal/db"
	"trans/internal/handler"
	"trans/internal/server"
	"trans/internal/storage"
)

func main() {
	cfg := config.Load()

	conn, err := db.Open(cfg)
	if err != nil {
		log.Fatalf("failed to initialize database: %v", err)
	}
	defer conn.Close()

	eng := storage.NewEngine(cfg)
	app := &handler.App{
		Cfg:     cfg,
		DB:      conn,
		Storage: eng,
		Limiter: auth.NewRateLimiter(10, 5*time.Minute),
	}

	// Periodic background GC for expired incomplete upload sessions and sessions table cleanup.
	gcStop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				now := time.Now().Unix()
				_, _, _ = eng.CleanupExpiredUploads(conn, false)
				_, _ = conn.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, now)
				_, _ = conn.Exec(`DELETE FROM login_attempts WHERE locked_until <= ? AND last_fail_at < ?`, now, now-7*24*3600)
				_, _ = conn.Exec(`DELETE FROM audit_logs WHERE created_at < ?`, now-90*24*3600)
			case <-gcStop:
				return
			}
		}
	}()

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           server.NewRouter(app),
		ReadHeaderTimeout: 30 * time.Second,
		WriteTimeout:      0, // Support multi-hour 20 GiB uploads/downloads cleanly
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("[TRANS] listening on %s (data=%s, max_file=%d bytes, chunk=%d bytes)",
			cfg.ListenAddr, cfg.DataDir, cfg.MaxFileSizeBytes, cfg.ChunkSizeBytes)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		log.Printf("[TRANS] received signal %v, shutting down gracefully...", sig)
	case err := <-errCh:
		log.Fatalf("[TRANS] server error: %v", err)
	}

	close(gcStop)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("[TRANS] shutdown error: %v", err)
	}
}

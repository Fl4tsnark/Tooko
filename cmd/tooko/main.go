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

	"tooko/internal/auth"
	"tooko/internal/config"
	"tooko/internal/hub"
	"tooko/internal/server"
	"tooko/internal/store"
	"tooko/web"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("invalid config: %v", err)
	}

	st, err := store.Open(cfg.DataDir)
	if err != nil {
		log.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	am, err := auth.NewWithSpaces(cfg.DataDir, cfg.Spaces, cfg.SessionDays, cfg.TrustProxy)
	if err != nil {
		log.Fatalf("failed to init auth: %v", err)
	}
	dynamicSpaces, err := st.ListDynamicSpaces()
	if err != nil {
		log.Fatalf("failed to load dynamic spaces: %v", err)
	}
	if err := am.LoadDynamicSpaces(dynamicSpaces); err != nil {
		log.Fatalf("failed to activate dynamic spaces: %v", err)
	}
	if !am.Enabled() {
		log.Printf("WARNING: TOOKO_PASSWORD is empty — web authentication is disabled")
	}

	wsHub := hub.New()
	staticFS, err := web.StaticFS()
	if err != nil {
		log.Fatalf("failed to load embedded static files: %v", err)
	}

	srv := server.New(cfg, st, am, wsHub, staticFS)
	srv.RunCleanup()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				srv.RunCleanup()
			case <-ctx.Done():
				return
			}
		}
	}()

	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("Tooko listening on :%s (data=%s, retention=%dd, maxUpload=%dMB)",
			cfg.Port, cfg.DataDir, cfg.FileRetentionDays, cfg.MaxUploadMB)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("shutting down...")
	wsHub.Close()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
}

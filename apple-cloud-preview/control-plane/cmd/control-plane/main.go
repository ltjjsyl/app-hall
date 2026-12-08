package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	controlplane "github.com/ltjjsyl/app-hall/apple-cloud-preview/control-plane"
)

func main() {
	cfg := controlplane.DefaultConfig()
	flag.StringVar(&cfg.ListenAddr, "addr", envOr("APPHALL_ADDR", cfg.ListenAddr), "HTTP listen address")
	flag.StringVar(&cfg.PublicBaseURL, "public-url", envOr("APPHALL_PUBLIC_URL", cfg.PublicBaseURL), "Public base URL for QR preview links")
	flag.StringVar(&cfg.LiveKitURL, "livekit-url", envOr("LIVEKIT_URL", cfg.LiveKitURL), "LiveKit WebRTC SFU URL")
	flag.StringVar(&cfg.LiveKitAPIKey, "livekit-key", envOr("LIVEKIT_API_KEY", cfg.LiveKitAPIKey), "LiveKit API Key")
	flag.StringVar(&cfg.LiveKitAPISecret, "livekit-secret", envOr("LIVEKIT_API_SECRET", cfg.LiveKitAPISecret), "LiveKit API Secret")
	flag.StringVar(&cfg.WebDir, "web-dir", envOr("APPHALL_WEB_DIR", cfg.WebDir), "Path to web portal & mobile viewer directory")
	flag.IntVar(&cfg.DefaultIdleSec, "idle-timeout", cfg.DefaultIdleSec, "Session idle timeout in seconds")
	flag.BoolVar(&cfg.SeedDemoArtifacts, "seed-demos", true, "Seed ready-to-preview iOS & macOS demo artifacts")
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	srv := controlplane.NewServer(cfg, nil)
	srv.StartReaper(ctx, 5*time.Second)

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("[control-plane] listening on %s (web=%s, livekit=%s)", cfg.ListenAddr, cfg.WebDir, cfg.LiveKitURL)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("[control-plane] fatal: %v", err)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

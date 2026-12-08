package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	macworker "github.com/ltjjsyl/app-hall/apple-cloud-preview/mac-worker"
)

func main() {
	cfg := macworker.DefaultAgentConfig()
	flag.StringVar(&cfg.ControlPlaneURL, "control-plane", envOr("APPHALL_CONTROL_PLANE", cfg.ControlPlaneURL), "Control Plane HTTP URL")
	flag.StringVar(&cfg.WorkerNode.ID, "worker-id", envOr("MAC_WORKER_ID", cfg.WorkerNode.ID), "Unique Mac worker node ID")
	flag.StringVar(&cfg.WorkerNode.Hostname, "hostname", cfg.WorkerNode.Hostname, "Mac node hostname")
	flag.StringVar(&cfg.WorkerNode.Chip, "chip", cfg.WorkerNode.Chip, "Apple Silicon chip description")
	flag.StringVar(&cfg.WorkerNode.Mode, "mode", envOr("MAC_WORKER_MODE", cfg.WorkerNode.Mode), "Execution mode: 'simulated' or 'darwin'")
	flag.IntVar(&cfg.WorkerNode.MaxIOSSlots, "ios-slots", cfg.WorkerNode.MaxIOSSlots, "Max concurrent iOS Simulators on this host")
	flag.IntVar(&cfg.WorkerNode.MaxMacOSSlots, "macos-slots", cfg.WorkerNode.MaxMacOSSlots, "Max concurrent Tart macOS VMs (<=2 per Apple SLA)")
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	agent := macworker.NewAgent(cfg)
	log.Printf("[mac-worker] starting node %s (mode=%s, chip=%q, ios_slots=%d, macos_vm_slots=%d) -> %s",
		cfg.WorkerNode.ID, cfg.WorkerNode.Mode, cfg.WorkerNode.Chip,
		cfg.WorkerNode.MaxIOSSlots, cfg.WorkerNode.MaxMacOSSlots, cfg.ControlPlaneURL)

	if err := agent.Run(ctx); err != nil {
		log.Fatalf("[mac-worker] fatal: %v", err)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

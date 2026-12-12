package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	macworker "github.com/ltjjsyl/app-hall/apple-cloud-preview/mac-worker"
	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

func main() {
	cfg := macworker.DefaultAgentConfig()
	defaultID := cfg.WorkerNode.ID
	defaultHost := cfg.WorkerNode.Hostname
	defaultChip := cfg.WorkerNode.Chip

	flag.StringVar(&cfg.ControlPlaneURL, "control-plane", envOr("APPHALL_CONTROL_PLANE", cfg.ControlPlaneURL), "Control Plane HTTP URL")
	flag.StringVar(&cfg.WorkerNode.ID, "worker-id", envOr("MAC_WORKER_ID", defaultID), "Unique worker node ID")
	flag.StringVar(&cfg.WorkerNode.Hostname, "hostname", envOr("MAC_WORKER_HOSTNAME", defaultHost), "Worker node hostname")
	flag.StringVar(&cfg.WorkerNode.Chip, "chip", envOr("MAC_WORKER_CHIP", defaultChip), "Hardware / accelerator description")
	flag.StringVar(&cfg.WorkerNode.Mode, "mode", envOr("MAC_WORKER_MODE", cfg.WorkerNode.Mode), "Execution mode: 'simulated', 'darwin', or 'simbox' (Ubuntu x86_64)")
	flag.IntVar(&cfg.WorkerNode.MaxIOSSlots, "ios-slots", cfg.WorkerNode.MaxIOSSlots, "Max concurrent iOS Simulators on this host")
	flag.IntVar(&cfg.WorkerNode.MaxMacOSSlots, "macos-slots", cfg.WorkerNode.MaxMacOSSlots, "Max concurrent macOS VMs (<=2 per Apple SLA)")

	// Ubuntu simbox backend flags (`--mode=simbox`)
	flag.StringVar(&cfg.Simbox.Binary, "simbox-bin", envOr("SIMBOX_BIN", cfg.Simbox.Binary), "Path to simbox CLI binary")
	flag.StringVar(&cfg.Simbox.WorkspaceRoot, "simbox-workspace", envOr("SIMBOX_WORKSPACE", cfg.Simbox.WorkspaceRoot), "Workspace root for simbox dev builds")
	flag.StringVar(&cfg.Simbox.DefaultDevice, "simbox-device", envOr("SIMBOX_DEVICE", cfg.Simbox.DefaultDevice), "Default simbox zero-VM iOS simulator device name")
	flag.StringVar(&cfg.Simbox.DefaultPreset, "simbox-preset", envOr("SIMBOX_PRESET", cfg.Simbox.DefaultPreset), "Default simbox simulator preset (e.g. iphone-18-pro)")
	flag.StringVar(&cfg.Simbox.GPUMode, "simbox-gpu", envOr("SIMBOX_GPU", cfg.Simbox.GPUMode), "Vulkan GPU backend for x86sim ('auto' or 'cpu')")
	flag.StringVar(&cfg.Simbox.MacOSVMName, "simbox-vm", envOr("SIMBOX_VM", cfg.Simbox.MacOSVMName), "Instant-wake simbox macOS KVM guest name")
	flag.StringVar(&cfg.Simbox.ServeListenAddr, "simbox-serve-addr", envOr("SIMBOX_SERVE_ADDR", cfg.Simbox.ServeListenAddr), "Listen address for simbox turbo serve H.264 stream")
	flag.Parse()

	switch cfg.WorkerNode.Mode {
	case protocol.WorkerModeSimulated, protocol.WorkerModeDarwin, protocol.WorkerModeSimbox:
	default:
		log.Fatalf("[mac-worker] unsupported --mode=%q (expected 'simulated', 'darwin', or 'simbox')", cfg.WorkerNode.Mode)
	}

	// Provide accurate Ubuntu Linux host metadata when running in --mode=simbox unless overridden by user.
	if cfg.WorkerNode.Mode == protocol.WorkerModeSimbox {
		if cfg.WorkerNode.ID == defaultID {
			cfg.WorkerNode.ID = "ubuntu-simbox-node-01"
		}
		if cfg.WorkerNode.Hostname == defaultHost {
			if h, err := os.Hostname(); err == nil && h != "" {
				cfg.WorkerNode.Hostname = h
			} else {
				cfg.WorkerNode.Hostname = "ubuntu-simbox-01.apphall.internal"
			}
		}
		if cfg.WorkerNode.Chip == defaultChip {
			cfg.WorkerNode.Chip = "Ubuntu x86_64 + simbox (x86sim Vulkan + KVM)"
		}
		cfg.WorkerNode.XcodeVersion = "27.2 (xtool slim)"
	}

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

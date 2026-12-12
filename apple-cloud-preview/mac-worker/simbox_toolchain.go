package macworker

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

var simboxSafeNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// SimboxToolchainConfig configures an Ubuntu/Linux worker powered by `anshpay/simbox`
// (`x86sim` + `xtool` zero-VM iOS simulators and `reims-vgpu` instant-wake macOS KVM).
// All invocations run strictly out-of-process via the `simbox` CLI boundary.
type SimboxToolchainConfig struct {
	Binary          string // Path or command name of `simbox` CLI (default: "simbox")
	WorkspaceRoot   string // Base directory for checked-out/scaffolded build projects
	DefaultDevice   string // Pre-warmed zero-VM iOS Simulator device name (e.g. "iphone18")
	DefaultPreset   string // Simbox native device preset (e.g. "iphone-18-pro", "iphone-18-pro-max")
	GPUMode         string // Vulkan acceleration mode: "auto" | "cpu"
	MacOSVMName     string // Instant-wake macOS KVM guest name (e.g. "macos26" or "macos27")
	ServeListenAddr string // Local H.264 browser viewer bind address for `simbox turbo serve`
}

func DefaultSimboxToolchainConfig() SimboxToolchainConfig {
	return SimboxToolchainConfig{
		Binary:          "simbox",
		WorkspaceRoot:   "/var/lib/apphall/simbox-jobs",
		DefaultDevice:   "iphone18",
		DefaultPreset:   "iphone-18-pro",
		GPUMode:         "auto",
		MacOSVMName:     "macos26",
		ServeListenAddr: "127.0.0.1:18080",
	}
}

func (c SimboxToolchainConfig) bin() string {
	if strings.TrimSpace(c.Binary) == "" {
		return "simbox"
	}
	return strings.TrimSpace(c.Binary)
}

func (c SimboxToolchainConfig) deviceOrDefault(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		n = strings.TrimSpace(c.DefaultDevice)
	}
	if n == "" {
		return "iphone18"
	}
	return n
}

func (c SimboxToolchainConfig) vmOrDefault(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		n = strings.TrimSpace(c.MacOSVMName)
	}
	if n == "" {
		return "macos26"
	}
	return n
}

// ValidateSimboxName enforces simbox's strict identifier pattern to prevent flag injection.
func ValidateSimboxName(name, label string) error {
	if !simboxSafeNameRe.MatchString(name) {
		return fmt.Errorf("invalid simbox %s %q: must match %s", label, name, simboxSafeNameRe.String())
	}
	return nil
}

// ValidateSimboxPath rejects NUL/newline control characters and leading '-' arguments.
func ValidateSimboxPath(p, label string) error {
	if p == "" {
		return fmt.Errorf("simbox %s must not be empty", label)
	}
	if strings.HasPrefix(p, "-") {
		return fmt.Errorf("simbox %s must not start with '-'", label)
	}
	for _, r := range p {
		if r == 0 || r == '\n' || r == '\r' {
			return fmt.Errorf("simbox %s contains forbidden control character", label)
		}
	}
	return nil
}

// BuildSimboxDevBuildCommand constructs the Linux Mac-free Swift/xtool build command.
// Note: `simbox dev build` supports zero-VM Apple platforms (`ios`, `tvos`, `watchos`, `visionos`).
// Full macOS desktop GUI apps are built/run inside `simbox vm` (`reims-vgpu` KVM).
func BuildSimboxDevBuildCommand(cfg SimboxToolchainConfig, projectDir string, job protocol.BuildJob) ([]string, error) {
	if job.Platform == protocol.PlatformMacOS {
		return nil, errors.New("simbox dev build targets zero-VM iOS/tvOS/watchOS/visionOS; route macOS apps through simbox vm KVM")
	}
	if err := ValidateSimboxPath(projectDir, "project directory"); err != nil {
		return nil, err
	}
	dev := cfg.deviceOrDefault("")
	if err := ValidateSimboxName(dev, "device"); err != nil {
		return nil, err
	}
	return []string{cfg.bin(), "dev", "build", projectDir, "--device", dev}, nil
}

// BuildSimboxDevNewCommand scaffolds a SwiftUI project when verifying an empty workspace on Ubuntu.
func BuildSimboxDevNewCommand(cfg SimboxToolchainConfig, appName, parentDir string) ([]string, error) {
	safeName := sanitizeSimboxAppName(appName)
	if err := ValidateSimboxName(safeName, "app name"); err != nil {
		return nil, err
	}
	if err := ValidateSimboxPath(parentDir, "parent directory"); err != nil {
		return nil, err
	}
	return []string{cfg.bin(), "dev", "new", safeName, parentDir}, nil
}

// SimboxNativePlan holds ordered out-of-process commands for a zero-VM Linux iOS Simulator session.
type SimboxNativePlan struct {
	CreateCmd     []string
	BootCmd       []string
	ThawCmd       []string // <300ms wake from zero-CPU cgroup v2 freeze
	FreezeCmd     []string // Return to 0% idle CPU when mobile viewer closes
	RunAppCmd     []string
	ServeStartCmd []string // H.264 browser streaming endpoint
	ServeStopCmd  []string
	ScreenshotCmd []string
	SnapshotCmd   []string
}

// BuildSimboxNativeLifecycleCommands prepares zero-VM `x86sim` + `simbox turbo` lifecycle commands.
func BuildSimboxNativeLifecycleCommands(cfg SimboxToolchainConfig, deviceName, projectDir, screenshotOut string) (SimboxNativePlan, error) {
	dev := cfg.deviceOrDefault(deviceName)
	if err := ValidateSimboxName(dev, "device"); err != nil {
		return SimboxNativePlan{}, err
	}
	preset := strings.TrimSpace(cfg.DefaultPreset)
	if preset == "" {
		preset = "iphone-18-pro"
	}
	if err := ValidateSimboxName(preset, "preset"); err != nil {
		return SimboxNativePlan{}, err
	}
	gpu := strings.TrimSpace(cfg.GPUMode)
	if gpu == "" {
		gpu = "auto"
	}
	listen := strings.TrimSpace(cfg.ServeListenAddr)
	if listen == "" {
		listen = "127.0.0.1:18080"
	}

	plan := SimboxNativePlan{
		CreateCmd:     []string{cfg.bin(), "native", "create", dev, "--preset", preset, "--gpu", gpu},
		BootCmd:       []string{cfg.bin(), "native", "boot", dev},
		ThawCmd:       []string{cfg.bin(), "turbo", "thaw", dev},
		FreezeCmd:     []string{cfg.bin(), "turbo", "freeze", dev},
		ServeStartCmd: []string{cfg.bin(), "turbo", "serve", "start", "--listen", listen},
		ServeStopCmd:  []string{cfg.bin(), "turbo", "serve", "stop"},
		SnapshotCmd:   []string{cfg.bin(), "turbo", "snapshot", dev, "--compact"},
	}
	if projectDir != "" {
		if err := ValidateSimboxPath(projectDir, "project directory"); err != nil {
			return SimboxNativePlan{}, err
		}
		plan.RunAppCmd = []string{cfg.bin(), "dev", "run", projectDir, "--device", dev, "--no-build"}
	}
	if screenshotOut != "" {
		if err := ValidateSimboxPath(screenshotOut, "screenshot path"); err != nil {
			return SimboxNativePlan{}, err
		}
		plan.ScreenshotCmd = []string{cfg.bin(), "native", "screenshot", dev, "--out", screenshotOut}
	}
	return plan, nil
}

// SimboxVMPlan holds ordered commands for instant-wake (~316ms) macOS KVM guests on Ubuntu (`reims-vgpu`).
type SimboxVMPlan struct {
	WakeCmd    []string
	StandbyCmd []string
	StatusCmd  []string
}

// BuildSimboxVMLifecycleCommands prepares QMP RAM standby/wake commands for `simbox vm`.
func BuildSimboxVMLifecycleCommands(cfg SimboxToolchainConfig, vmName string) (SimboxVMPlan, error) {
	vm := cfg.vmOrDefault(vmName)
	if err := ValidateSimboxName(vm, "vm name"); err != nil {
		return SimboxVMPlan{}, err
	}
	return SimboxVMPlan{
		WakeCmd:    []string{cfg.bin(), "vm", "wake", vm, "--wait-ssh", "--pin"},
		StandbyCmd: []string{cfg.bin(), "vm", "standby", vm},
		StatusCmd:  []string{cfg.bin(), "vm", "status", vm},
	}, nil
}

// BuildSimboxHIDCommand translates a normalized mobile HIDEvent into a `simbox native` CLI invocation.
func BuildSimboxHIDCommand(cfg SimboxToolchainConfig, deviceName string, ev protocol.HIDEvent, pointW, pointH int) []string {
	dev := cfg.deviceOrDefault(deviceName)
	if ValidateSimboxName(dev, "device") != nil {
		return nil
	}
	if pointW <= 0 {
		pointW = 393
	}
	if pointH <= 0 {
		pointH = 852
	}

	px := int(clamp01(ev.X) * float64(pointW))
	py := int(clamp01(ev.Y) * float64(pointH))

	switch ev.Type {
	case protocol.HIDTouchDown, protocol.HIDMouseClick:
		return []string{cfg.bin(), "native", "tap", dev, strconv.Itoa(px), strconv.Itoa(py)}
	case protocol.HIDMouseMoveAbs:
		return []string{
			cfg.bin(), "native", "pointer", dev, "at",
			"--nx", fmt.Sprintf("%.4f", clamp01(ev.X)),
			"--ny", fmt.Sprintf("%.4f", clamp01(ev.Y)),
		}
	case protocol.HIDTextInput:
		if ev.Text == "" || strings.ContainsRune(ev.Text, 0) {
			return nil
		}
		return []string{cfg.bin(), "native", "type", dev, ev.Text}
	case protocol.HIDSystemAction:
		switch ev.Action {
		case "rotate":
			return []string{cfg.bin(), "native", "rotate", dev, "left"}
		case "home":
			return []string{cfg.bin(), "native", "button", dev, "home"}
		case "shake":
			return []string{cfg.bin(), "turbo", "snapshot", dev, "--compact"}
		}
	}
	return nil
}

// SimboxArtifactPath returns the conventional `.app` output path produced by `xtool`/`simbox dev build`.
func SimboxArtifactPath(projectDir, scheme string) string {
	name := sanitizeSimboxAppName(scheme)
	if name == "" {
		name = "App"
	}
	return filepath.Join(projectDir, "xtool", name+".app")
}

func sanitizeSimboxAppName(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := strings.TrimLeft(b.String(), "-_")
	if out == "" {
		return "CloudApp"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

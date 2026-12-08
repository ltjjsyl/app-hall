package macworker

import (
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

// DarwinToolchainConfig configures paths on a physical Apple Silicon Mac worker host.
type DarwinToolchainConfig struct {
	WarmCacheRoot       string
	WorkspaceRoot       string
	CompilationCacheDir string
	BaseSimulatorUDID   string
	TartGoldenImage     string
	MacStreamerBin      string
}

func DefaultDarwinToolchainConfig() DarwinToolchainConfig {
	return DarwinToolchainConfig{
		WarmCacheRoot:       "/Volumes/FastNVMe/WarmCache",
		WorkspaceRoot:       "/Volumes/FastNVMe/Jobs",
		CompilationCacheDir: "/Volumes/FastNVMe/XcodeCompilationCache",
		BaseSimulatorUDID:   "booted-template-iphone16pro",
		TartGoldenImage:     "ghcr.io/apphall/macos-sequoia-kiosk:15.2",
		MacStreamerBin:      "/usr/local/bin/mac-streamer",
	}
}

// BuildAPFSCoWCloneCommand builds the macOS APFS Copy-on-Write (`cp -c -R`) command
// that clones a multi-gigabyte pre-warmed DerivedData directory in ~0.1 seconds with zero extra blocks.
func BuildAPFSCoWCloneCommand(warmSourceDir, jobWorkspaceDir string) []string {
	return []string{"cp", "-c", "-R", warmSourceDir, jobWorkspaceDir}
}

// BuildXcodebuildCommand constructs the zero-signing incremental `xcodebuild` command
// for either iOS Simulator (arm64 native on Apple Silicon) or macOS (local Ad-Hoc '-' signature).
func BuildXcodebuildCommand(job protocol.BuildJob, derivedDataPath, compilationCacheDir string) []string {
	scheme := job.Scheme
	if scheme == "" {
		scheme = "App"
	}

	args := []string{
		"xcodebuild",
		"-scheme", scheme,
		"-configuration", "Debug",
		"-derivedDataPath", derivedDataPath,
		"COMPILER_INDEX_STORE_ENABLE=NO",
		"STATELESS_COMPILATION_CACHE_ENABLE=YES",
	}
	if compilationCacheDir != "" {
		args = append(args, "COMPILATION_CACHE_CAS_PATH="+compilationCacheDir)
	}

	if job.Platform == protocol.PlatformMacOS {
		// macOS App: Native arm64 build with Ad-Hoc local signing (`-`), avoiding Developer ID / Profile prompts.
		args = append(args,
			"-destination", "platform=macOS,arch=arm64",
			"ARCHS=arm64",
			"ONLY_ACTIVE_ARCH=YES",
			"CODE_SIGN_IDENTITY=-",
			"CODE_SIGNING_REQUIRED=NO",
			"ENABLE_HARDENED_RUNTIME=NO",
			"build",
		)
	} else {
		// iOS App: Native arm64 Simulator build without any code signing requirement.
		args = append(args,
			"-sdk", "iphonesimulator",
			"-destination", "generic/platform=iOS Simulator",
			"ARCHS=arm64",
			"ONLY_ACTIVE_ARCH=YES",
			"CODE_SIGNING_ALLOWED=NO",
			"build",
		)
	}
	return args
}

// SimctlPlan holds the ordered commands to provision, launch, and clean up an isolated iOS Simulator.
type SimctlPlan struct {
	CloneCmd   []string
	BootCmd    []string
	InstallCmd []string
	LaunchCmd  []string
	DeleteCmd  []string
}

// BuildSimctlLifecycleCommands prepares process-isolated `xcrun simctl` commands for an iOS preview session.
func BuildSimctlLifecycleCommands(baseUDID, sessionSandboxID, appBundlePath, bundleID string) SimctlPlan {
	return SimctlPlan{
		CloneCmd:   []string{"xcrun", "simctl", "clone", baseUDID, sessionSandboxID},
		BootCmd:    []string{"xcrun", "simctl", "boot", sessionSandboxID},
		InstallCmd: []string{"xcrun", "simctl", "install", sessionSandboxID, appBundlePath},
		LaunchCmd:  []string{"xcrun", "simctl", "launch", "--console-pty", sessionSandboxID, bundleID},
		DeleteCmd:  []string{"xcrun", "simctl", "delete", sessionSandboxID},
	}
}

// TartVMPlan holds the ordered commands to clone, configure HiDPI virtual display, run, and destroy
// an ephemeral macOS guest VM using Cirrus Labs Tart (Apple Virtualization.framework).
type TartVMPlan struct {
	CloneCmd  []string
	ConfigCmd []string
	RunCmd    []string
	StopCmd   []string
	DeleteCmd []string
}

// BuildTartLifecycleCommands prepares VM-isolated Tart commands for a macOS desktop preview session.
func BuildTartLifecycleCommands(goldenImage, vmName string, width, height int) TartVMPlan {
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 800
	}
	displaySpec := fmt.Sprintf("%dx%d", width, height)
	return TartVMPlan{
		CloneCmd:  []string{"tart", "clone", goldenImage, vmName},
		ConfigCmd: []string{"tart", "set", vmName, "--display", displaySpec},
		RunCmd:    []string{"tart", "run", "--no-graphics", "--net-softnet-allow=10.0.0.0/8", vmName},
		StopCmd:   []string{"tart", "stop", vmName},
		DeleteCmd: []string{"tart", "delete", vmName},
	}
}

// BuildIDBHIDCommand translates a normalized mobile HIDEvent into a Facebook `idb` CLI invocation
// for an iOS Simulator instance.
func BuildIDBHIDCommand(udid string, ev protocol.HIDEvent, pointW, pointH int) []string {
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
		return []string{"idb", "ui", "tap", "--udid", udid, strconv.Itoa(px), strconv.Itoa(py)}
	case protocol.HIDTouchMove:
		endX := int(clamp01(ev.X+ev.DX) * float64(pointW))
		endY := int(clamp01(ev.Y+ev.DY) * float64(pointH))
		return []string{"idb", "ui", "swipe", "--udid", udid,
			strconv.Itoa(px), strconv.Itoa(py), strconv.Itoa(endX), strconv.Itoa(endY), "--duration", "0.08"}
	case protocol.HIDTextInput:
		return []string{"idb", "ui", "text", "--udid", udid, ev.Text}
	case protocol.HIDSystemAction:
		if ev.Action == "home" {
			return []string{"idb", "ui", "button", "--udid", udid, "HOME"}
		}
	}
	return nil
}

// ArtifactOutputPath computes the built `.app` bundle directory under Xcode DerivedData.
func ArtifactOutputPath(derivedDataPath, appName string, platform protocol.PlatformType) string {
	subdir := "Debug-iphonesimulator"
	if platform == protocol.PlatformMacOS {
		subdir = "Debug"
	}
	return filepath.Join(derivedDataPath, "Build", "Products", subdir, appName+".app")
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

package macworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	controlplane "github.com/ltjjsyl/app-hall/apple-cloud-preview/control-plane"
	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

func TestSimboxToolchainCommandBuilders(t *testing.T) {
	cfg := DefaultSimboxToolchainConfig()

	// 1. iOS zero-VM build command (`simbox dev build`)
	iosBuildCmd, err := BuildSimboxDevBuildCommand(cfg, "/var/lib/apphall/simbox-jobs/bld-1", protocol.BuildJob{
		ID:       "bld-1",
		Scheme:   "FinPulseApp",
		Platform: protocol.PlatformIOS,
	})
	if err != nil {
		t.Fatalf("BuildSimboxDevBuildCommand iOS failed: %v", err)
	}
	if strings.Join(iosBuildCmd, " ") != "simbox dev build /var/lib/apphall/simbox-jobs/bld-1 --device iphone18" {
		t.Fatalf("unexpected simbox dev build cmd: %v", iosBuildCmd)
	}

	// 2. macOS GUI app rejected from zero-VM dev build (must use `simbox vm` KVM)
	if _, err := BuildSimboxDevBuildCommand(cfg, "/tmp/macapp", protocol.BuildJob{Platform: protocol.PlatformMacOS}); err == nil {
		t.Fatalf("expected error for macOS platform on zero-VM simbox dev build")
	}

	// 3. Flag injection / invalid path protection
	if _, err := BuildSimboxDevBuildCommand(cfg, "--evil-flag", protocol.BuildJob{Platform: protocol.PlatformIOS}); err == nil {
		t.Fatalf("expected leading '-' project path to be rejected")
	}
	if err := ValidateSimboxName("../escape", "device"); err == nil {
		t.Fatalf("expected path traversal device name to be rejected")
	}

	// 4. Native lifecycle commands (thaw/freeze/create/boot/serve)
	plan, err := BuildSimboxNativeLifecycleCommands(cfg, "iphone18", "/var/lib/apphall/simbox-jobs/bld-1", "/tmp/shot.png")
	if err != nil {
		t.Fatalf("BuildSimboxNativeLifecycleCommands failed: %v", err)
	}
	if strings.Join(plan.ThawCmd, " ") != "simbox turbo thaw iphone18" {
		t.Fatalf("unexpected thaw cmd: %v", plan.ThawCmd)
	}
	if strings.Join(plan.FreezeCmd, " ") != "simbox turbo freeze iphone18" {
		t.Fatalf("unexpected freeze cmd: %v", plan.FreezeCmd)
	}
	if strings.Join(plan.CreateCmd, " ") != "simbox native create iphone18 --preset iphone-18-pro --gpu auto" {
		t.Fatalf("unexpected create cmd: %v", plan.CreateCmd)
	}
	if strings.Join(plan.ServeStartCmd, " ") != "simbox turbo serve start --listen 127.0.0.1:18080" {
		t.Fatalf("unexpected serve start cmd: %v", plan.ServeStartCmd)
	}

	// 5. macOS KVM instant-wake / standby commands
	vmPlan, err := BuildSimboxVMLifecycleCommands(cfg, "macos26")
	if err != nil {
		t.Fatalf("BuildSimboxVMLifecycleCommands failed: %v", err)
	}
	if strings.Join(vmPlan.WakeCmd, " ") != "simbox vm wake macos26 --wait-ssh --pin" {
		t.Fatalf("unexpected vm wake cmd: %v", vmPlan.WakeCmd)
	}
	if strings.Join(vmPlan.StandbyCmd, " ") != "simbox vm standby macos26" {
		t.Fatalf("unexpected vm standby cmd: %v", vmPlan.StandbyCmd)
	}

	// 6. HID commands (tap, type, pointer, rotate)
	tapCmd := BuildSimboxHIDCommand(cfg, "iphone18", protocol.HIDEvent{Type: protocol.HIDTouchDown, X: 0.5, Y: 0.25}, 400, 800)
	if strings.Join(tapCmd, " ") != "simbox native tap iphone18 200 200" {
		t.Fatalf("unexpected tap cmd: %v", tapCmd)
	}
	typeCmd := BuildSimboxHIDCommand(cfg, "iphone18", protocol.HIDEvent{Type: protocol.HIDTextInput, Text: "HelloUbuntu"}, 400, 800)
	if strings.Join(typeCmd, " ") != "simbox native type iphone18 HelloUbuntu" {
		t.Fatalf("unexpected type cmd: %v", typeCmd)
	}
	rotCmd := BuildSimboxHIDCommand(cfg, "iphone18", protocol.HIDEvent{Type: protocol.HIDSystemAction, Action: "rotate"}, 400, 800)
	if strings.Join(rotCmd, " ") != "simbox native rotate iphone18 left" {
		t.Fatalf("unexpected rotate cmd: %v", rotCmd)
	}
}

func TestSimboxModeEndToEndWithMockRunner(t *testing.T) {
	cpCfg := controlplane.DefaultConfig()
	cpCfg.WebDir = ""
	cpCfg.SeedDemoArtifacts = false
	srv := controlplane.NewServer(cpCfg, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var (
		cmdMu    sync.Mutex
		recorded []string
	)
	mockRunner := func(_ context.Context, name string, args ...string) ([]byte, error) {
		full := name + " " + strings.Join(args, " ")
		cmdMu.Lock()
		recorded = append(recorded, full)
		cmdMu.Unlock()

		// Simulate thaw failing once to verify automatic cold fallback (create + boot)
		if strings.Contains(full, "turbo thaw") {
			return []byte("not frozen"), errors.New("device not frozen")
		}
		return []byte("ok"), nil
	}
	hasCmd := func(substr string) bool {
		cmdMu.Lock()
		defer cmdMu.Unlock()
		for _, c := range recorded {
			if strings.Contains(c, substr) {
				return true
			}
		}
		return false
	}

	agentCfg := DefaultAgentConfig()
	agentCfg.ControlPlaneURL = ts.URL
	agentCfg.PollInterval = 30 * time.Millisecond
	agentCfg.WorkerNode.ID = "ubuntu-simbox-e2e"
	agentCfg.WorkerNode.Mode = protocol.WorkerModeSimbox
	agentCfg.WorkerNode.Chip = "Ubuntu x86_64 + simbox (x86sim Vulkan + KVM)"
	agentCfg.CommandRunner = mockRunner

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent := NewAgent(agentCfg)
	go func() { _ = agent.Run(ctx) }()

	// Wait for worker registration
	waitUntil(t, 3*time.Second, func() bool {
		return len(srv.Store().ListWorkers(time.Now())) == 1
	}, "simbox worker registration")

	// 1. Trigger iOS zero-VM build on Ubuntu simbox
	bResp, err := http.Post(ts.URL+"/api/v1/builds", "application/json",
		bytes.NewBufferString(`{"app_name":"UbuntuSwiftApp","platform":"ios_simulator","repo_url":"https://github.com/example/app.git","scheme":"UbuntuSwiftApp"}`))
	if err != nil {
		t.Fatalf("create iOS build failed: %v", err)
	}
	var iosBuild protocol.BuildJob
	_ = json.NewDecoder(bResp.Body).Decode(&iosBuild)
	bResp.Body.Close()

	waitUntil(t, 4*time.Second, func() bool {
		b, err := srv.Store().GetBuild(iosBuild.ID)
		return err == nil && b.Status == protocol.BuildReady && !b.BuildSlotActive
	}, "simbox iOS build ready & slot released")

	if !hasCmd("simbox dev build") {
		t.Fatalf("expected `simbox dev build` to be executed, got %v", recorded)
	}

	// 2. Open on-demand mobile preview session for the iOS build -> verify simbox isolation type
	sResp, err := http.Post(ts.URL+"/api/v1/sessions", "application/json",
		bytes.NewBufferString(`{"build_id":"`+iosBuild.ID+`"}`))
	if err != nil {
		t.Fatalf("create iOS session failed: %v", err)
	}
	var iosSess protocol.PreviewSession
	_ = json.NewDecoder(sResp.Body).Decode(&iosSess)
	sResp.Body.Close()

	if iosSess.IsolationType != "simbox-x86sim-zero-vm" || !strings.HasPrefix(iosSess.SandboxID, "simbox-ios-") {
		t.Fatalf("unexpected simbox iOS session metadata: %+v", iosSess)
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + iosSess.RelayWSPath + "?role=viewer"
	viewerWS, err := controlplane.DialWebSocket(wsURL)
	if err != nil {
		t.Fatalf("viewer ws connect failed: %v", err)
	}

	// Wait for first decorated simbox FrameState
	var gotSimboxFrame bool
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var msg protocol.WSMessage
		if err := viewerWS.ReadJSON(&msg); err != nil {
			t.Fatalf("viewer read failed: %v", err)
		}
		if msg.Type == "frame_state" && msg.Frame != nil && strings.Contains(msg.Frame.CaptureBackend, "x86sim") {
			gotSimboxFrame = true
			break
		}
	}
	if !gotSimboxFrame {
		t.Fatalf("expected FrameState with x86sim CaptureBackend")
	}

	// Verify thaw fallback executed create + boot + dev run + turbo serve
	if !hasCmd("simbox turbo thaw iphone18") || !hasCmd("simbox native create iphone18") || !hasCmd("simbox turbo serve start") {
		t.Fatalf("expected simbox native boot/serve sequence, got %v", recorded)
	}

	// Send HID tap & text input from phone -> verify forwarded to `simbox native tap` & `simbox native type`
	_ = viewerWS.WriteJSON(protocol.WSMessage{
		Type: "hid_event",
		HID:  &protocol.HIDEvent{Seq: 1, Type: protocol.HIDTouchDown, X: 0.5, Y: 0.5},
	})
	_ = viewerWS.WriteJSON(protocol.WSMessage{
		Type: "hid_event",
		HID:  &protocol.HIDEvent{Seq: 2, Type: protocol.HIDTextInput, Text: "UbuntuCloud"},
	})

	waitUntil(t, 3*time.Second, func() bool {
		return hasCmd("simbox native tap iphone18") && hasCmd("simbox native type iphone18 UbuntuCloud")
	}, "simbox HID tap & text command forwarding")
	_ = viewerWS.Close()

	// Terminate iOS session -> verify `simbox turbo freeze` zero-CPU reclaim
	reqDel, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/sessions/"+iosSess.ID, nil)
	delResp, err := http.DefaultClient.Do(reqDel)
	if err != nil {
		t.Fatalf("DELETE iOS session failed: %v", err)
	}
	delResp.Body.Close()

	waitUntil(t, 3*time.Second, func() bool {
		return hasCmd("simbox turbo freeze iphone18")
	}, "simbox turbo freeze on session teardown")

	// 3. Verify macOS build routes through `simbox vm wake` and returns to `simbox vm standby` immediately
	mbResp, err := http.Post(ts.URL+"/api/v1/builds", "application/json",
		bytes.NewBufferString(`{"app_name":"UbuntuMacApp","platform":"macos_vm","scheme":"UbuntuMacApp"}`))
	if err != nil {
		t.Fatalf("create macOS build failed: %v", err)
	}
	var macBuild protocol.BuildJob
	_ = json.NewDecoder(mbResp.Body).Decode(&macBuild)
	mbResp.Body.Close()

	waitUntil(t, 4*time.Second, func() bool {
		b, err := srv.Store().GetBuild(macBuild.ID)
		return err == nil && b.Status == protocol.BuildReady && !b.BuildSlotActive
	}, "simbox macOS KVM build ready")

	if !hasCmd("simbox vm wake macos26 --wait-ssh --pin") || !hasCmd("simbox vm standby macos26") {
		t.Fatalf("expected simbox vm wake & standby for macOS build, got %v", recorded)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

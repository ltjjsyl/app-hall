package macworker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	controlplane "github.com/ltjjsyl/app-hall/apple-cloud-preview/control-plane"
	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

func TestDarwinToolchainCommandBuilders(t *testing.T) {
	cow := BuildAPFSCoWCloneCommand("/Volumes/NVMe/Warm/App", "/Volumes/NVMe/Jobs/bld-1")
	if strings.Join(cow, " ") != "cp -c -R /Volumes/NVMe/Warm/App /Volumes/NVMe/Jobs/bld-1" {
		t.Fatalf("unexpected APFS CoW command: %v", cow)
	}

	iosCmd := BuildXcodebuildCommand(protocol.BuildJob{
		Scheme:   "FinPulseApp",
		Platform: protocol.PlatformIOS,
	}, "/tmp/dd", "/tmp/cas")
	iosJoined := strings.Join(iosCmd, " ")
	if !strings.Contains(iosJoined, "-sdk iphonesimulator") || !strings.Contains(iosJoined, "CODE_SIGNING_ALLOWED=NO") {
		t.Fatalf("iOS xcodebuild command missing zero-signing simulator flags: %s", iosJoined)
	}

	macCmd := BuildXcodebuildCommand(protocol.BuildJob{
		Scheme:   "DeskFlowMac",
		Platform: protocol.PlatformMacOS,
	}, "/tmp/dd", "/tmp/cas")
	macJoined := strings.Join(macCmd, " ")
	if !strings.Contains(macJoined, "platform=macOS,arch=arm64") || !strings.Contains(macJoined, "CODE_SIGN_IDENTITY=-") {
		t.Fatalf("macOS xcodebuild command missing Ad-Hoc arm64 flags: %s", macJoined)
	}

	tartPlan := BuildTartLifecycleCommands("ghcr.io/apphall/sequoia:15.2", "tart-vm-ses-1", 1280, 800)
	if strings.Join(tartPlan.ConfigCmd, " ") != "tart set tart-vm-ses-1 --display 1280x800" {
		t.Fatalf("unexpected Tart display config command: %v", tartPlan.ConfigCmd)
	}

	idbTap := BuildIDBHIDCommand("udid-1", protocol.HIDEvent{
		Type: protocol.HIDTouchDown,
		X:    0.5,
		Y:    0.5,
	}, 400, 800)
	if strings.Join(idbTap, " ") != "idb ui tap --udid udid-1 200 400" {
		t.Fatalf("unexpected idb tap command: %v", idbTap)
	}
}

func TestSimulatedSandboxIOSAndMacOSInteractions(t *testing.T) {
	// 1. Verify iOS Simulator direct touch, Home button, Shake debug menu, and Native IME sync
	iosSB := NewSimulatedSandbox(protocol.PreviewSession{
		ID:             "ses-ios-1",
		AppName:        "FinPulse iOS",
		BundleID:       "com.apphall.finpulse",
		Platform:       protocol.PlatformIOS,
		ViewportWidth:  393,
		ViewportHeight: 852,
	})

	// Tap "+ 触发实时数据脉冲" button at (0.50, 0.38)
	beforeMetric := iosSB.Snapshot(0).MetricValue
	_, _ = iosSB.HandleHID(protocol.HIDEvent{Type: protocol.HIDTouchDown, X: 0.50, Y: 0.38})
	afterTap, logLine := iosSB.HandleHID(protocol.HIDEvent{Type: protocol.HIDTouchUp, X: 0.50, Y: 0.38})
	if afterTap.MetricValue <= beforeMetric || !strings.Contains(logLine, "FinPulse.Action") {
		t.Fatalf("expected metric increment on iOS button tap, got metric=%d log=%q", afterTap.MetricValue, logLine)
	}

	// Inject mobile native IME text
	afterIME, _ := iosSB.HandleHID(protocol.HIDEvent{Type: protocol.HIDTextInput, Text: "云端真机级触控验证通过"})
	if afterIME.InputText != "云端真机级触控验证通过" {
		t.Fatalf("expected IME text updated, got %q", afterIME.InputText)
	}

	// Press Home button -> SpringBoard
	afterHome, _ := iosSB.HandleHID(protocol.HIDEvent{Type: protocol.HIDSystemAction, Action: "home"})
	if afterHome.ActiveScreen != "springboard" {
		t.Fatalf("expected springboard screen after Home button, got %s", afterHome.ActiveScreen)
	}

	// 2. Verify macOS Virtual Trackpad relative hover, Right-Click Context Menu, and ⌘N shortcut
	macSB := NewSimulatedSandbox(protocol.PreviewSession{
		ID:             "ses-mac-1",
		AppName:        "DeskFlow Studio",
		BundleID:       "com.apphall.deskflow",
		Platform:       protocol.PlatformMacOS,
		ViewportWidth:  1280,
		ViewportHeight: 800,
	})

	// Move virtual trackpad cursor over "+ 新建画布 (⌘N)" button at (0.38, 0.11)
	hoverFrame, _ := macSB.HandleHID(protocol.HIDEvent{
		Type: protocol.HIDMouseMoveAbs,
		X:    0.38,
		Y:    0.11,
	})
	if hoverFrame.HoveredID != "mac_new_tab" {
		t.Fatalf("expected macOS onHover hit 'mac_new_tab', got %q", hoverFrame.HoveredID)
	}

	// Right-click opens context menu
	ctxFrame, _ := macSB.HandleHID(protocol.HIDEvent{
		Type:   protocol.HIDMouseClick,
		Button: "right",
	})
	if ctxFrame.ContextMenu == nil || !ctxFrame.ContextMenu.Visible {
		t.Fatalf("expected macOS right-click context menu visible")
	}

	// Send ⌘N shortcut -> adds a 3rd tab
	cmdNFrame, _ := macSB.HandleHID(protocol.HIDEvent{
		Type:      protocol.HIDKeyCombo,
		Key:       "n",
		Modifiers: []string{"cmd"},
	})
	if len(cmdNFrame.OpenTabs) != 3 {
		t.Fatalf("expected 3 open tabs after ⌘N, got %v", cmdNFrame.OpenTabs)
	}
}

func TestEndToEndAgentAndControlPlaneLoop(t *testing.T) {
	cpCfg := controlplane.DefaultConfig()
	cpCfg.WebDir = ""
	srv := controlplane.NewServer(cpCfg, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	agentCfg := DefaultAgentConfig()
	agentCfg.ControlPlaneURL = ts.URL
	agentCfg.PollInterval = 40 * time.Millisecond
	agentCfg.SimulatedBuildDelay = 25 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent := NewAgent(agentCfg)
	go func() { _ = agent.Run(ctx) }()

	// Submit a new build and wait for worker to pick it up and reach BuildReady
	resp, err := http.Post(ts.URL+"/api/v1/builds", "application/json",
		bytes.NewBufferString(`{"app_name":"CloudSketch Mac","platform":"macos_vm","scheme":"CloudSketch","use_warm_cache":true}`))
	if err != nil {
		t.Fatalf("create build failed: %v", err)
	}
	var created protocol.BuildJob
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	deadline := time.Now().Add(4 * time.Second)
	var readyJob protocol.BuildJob
	for time.Now().Before(deadline) {
		r, err := http.Get(ts.URL + "/api/v1/builds/" + created.ID)
		if err == nil {
			_ = json.NewDecoder(r.Body).Decode(&readyJob)
			r.Body.Close()
			if readyJob.Status == protocol.BuildReady {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if readyJob.Status != protocol.BuildReady {
		t.Fatalf("expected build to reach BuildReady, last status=%s", readyJob.Status)
	}

	// Launch on-demand mobile preview session for the newly built macOS App
	sResp, err := http.Post(ts.URL+"/api/v1/sessions", "application/json",
		bytes.NewBufferString(`{"build_id":"`+created.ID+`"}`))
	if err != nil {
		t.Fatalf("create session failed: %v", err)
	}
	var sess protocol.PreviewSession
	_ = json.NewDecoder(sResp.Body).Decode(&sess)
	sResp.Body.Close()

	// Connect mobile viewer WS and verify live frame arrives from mac-worker
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + sess.RelayWSPath + "?role=viewer"
	viewerWS, err := controlplane.DialWebSocket(wsURL)
	if err != nil {
		t.Fatalf("viewer ws connect failed: %v", err)
	}
	defer viewerWS.Close()

	var gotFrame bool
	waitEnd := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitEnd) {
		var msg protocol.WSMessage
		if err := viewerWS.ReadJSON(&msg); err != nil {
			t.Fatalf("read ws message: %v", err)
		}
		if msg.Type == "frame_state" && msg.Frame != nil && msg.Frame.AppName == "CloudSketch Mac" {
			gotFrame = true
			break
		}
	}
	if !gotFrame {
		t.Fatalf("did not receive live FrameState for CloudSketch Mac")
	}
}

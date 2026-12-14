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

func TestClosedLoopSelfHealingHotReloadAndRollback(t *testing.T) {
	cpCfg := controlplane.DefaultConfig()
	cpCfg.WebDir = ""
	srv := controlplane.NewServer(cpCfg, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	agentCfg := DefaultAgentConfig()
	agentCfg.ControlPlaneURL = ts.URL
	agentCfg.PollInterval = 30 * time.Millisecond
	agentCfg.SimulatedBuildDelay = 25 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent := NewAgent(agentCfg)
	go func() { _ = agent.Run(ctx) }()

	waitUntil(t, 3*time.Second, func() bool {
		return len(srv.Store().ListWorkers(time.Now())) == 1
	}, "worker registered")

	// 1. Mobile opens live preview session for v1 FinPulse iOS
	sResp, err := http.Post(ts.URL+"/api/v1/sessions", "application/json",
		bytes.NewBufferString(`{"build_id":"bld-ios-finpulse"}`))
	if err != nil {
		t.Fatalf("create session failed: %v", err)
	}
	var sess protocol.PreviewSession
	_ = json.NewDecoder(sResp.Body).Decode(&sess)
	sResp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + sess.RelayWSPath + "?role=viewer"
	viewerWS, err := controlplane.DialWebSocket(wsURL)
	if err != nil {
		t.Fatalf("viewer WS dial failed: %v", err)
	}
	defer viewerWS.Close()

	// Confirm initial v1 frame arrives
	waitForFrame := func(pred func(*protocol.FrameState) bool, desc string) *protocol.FrameState {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			var msg protocol.WSMessage
			if err := viewerWS.ReadJSON(&msg); err != nil {
				t.Fatalf("viewer WS disconnected unexpectedly while waiting for %s: %v", desc, err)
			}
			if msg.Type == "frame_state" && msg.Frame != nil && pred(msg.Frame) {
				return msg.Frame
			}
		}
		t.Fatalf("timed out waiting for frame condition: %s", desc)
		return nil
	}

	v1Frame := waitForFrame(func(f *protocol.FrameState) bool {
		return f.Revision == 1 && f.AppName == "FinPulse iOS"
	}, "initial v1 frame")
	if v1Frame.Theme != nil {
		t.Fatalf("expected nil theme overrides on v1 baseline")
	}

	// 2. Submit mobile feedback WITH simulated compile error on attempt 1 -> verify self-healing & hot reload!
	fbPayload := `{
		"session_id": "` + sess.ID + `",
		"build_id": "bld-ios-finpulse",
		"comment": "把按钮改成翡翠绿大圆角，文案改为「立即确认」",
		"element_id": "btn_pulse_action",
		"element_label": "+ 触发实时数据脉冲",
		"simulate_compile_error": true
	}`
	fbResp, err := http.Post(ts.URL+"/api/v1/feedback", "application/json", bytes.NewBufferString(fbPayload))
	if err != nil {
		t.Fatalf("POST /api/v1/feedback failed: %v", err)
	}
	if fbResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d", fbResp.StatusCode)
	}
	var fbCreated protocol.FeedbackTask
	_ = json.NewDecoder(fbResp.Body).Decode(&fbCreated)
	fbResp.Body.Close()

	// Wait on the SAME open mobile WebSocket for v2 hot-reloaded frame (zero disconnect!)
	v2Frame := waitForFrame(func(f *protocol.FrameState) bool {
		return f.Revision == 2 && f.Theme != nil && f.Theme.AccentColor == "#10b981"
	}, "hot-reloaded v2 emerald frame")

	if v2Frame.Theme.ButtonCornerRadius != 24 || v2Frame.Theme.PrimaryButtonLabel != "立即确认" {
		t.Fatalf("unexpected v2 hot-reloaded theme: %+v", v2Frame.Theme)
	}

	// Verify feedback audit record captured 2 self-healing attempts & unified diff
	fbGet, err := http.Get(ts.URL + "/api/v1/feedback/" + fbCreated.ID)
	if err != nil {
		t.Fatalf("GET feedback failed: %v", err)
	}
	var fbFinal protocol.FeedbackTask
	_ = json.NewDecoder(fbGet.Body).Decode(&fbFinal)
	fbGet.Body.Close()

	if fbFinal.Status != protocol.FeedbackHotReloaded {
		t.Fatalf("expected status hot_reloaded, got %s", fbFinal.Status)
	}
	if fbFinal.Attempts != 2 {
		t.Fatalf("expected 2 self-healing attempts (1 simulated failure + 1 auto-fix), got %d", fbFinal.Attempts)
	}
	if !strings.Contains(fbFinal.UnifiedDiff, "+    private let accentHex = \"#10b981\"") {
		t.Fatalf("expected unified diff with emerald accent, got:\n%s", fbFinal.UnifiedDiff)
	}

	// 3. Verify PR Draft generation endpoint
	prResp, err := http.Post(ts.URL+"/api/v1/feedback/"+fbCreated.ID+"/pr", "application/json", nil)
	if err != nil {
		t.Fatalf("POST PR draft failed: %v", err)
	}
	var pr protocol.PRDraft
	_ = json.NewDecoder(prResp.Body).Decode(&pr)
	prResp.Body.Close()
	if !strings.Contains(pr.Body, "Unified Diff") || !strings.Contains(pr.HeadBranch, "preview/") {
		t.Fatalf("unexpected PR draft: %+v", pr)
	}

	// 4. Verify in-place rollback back to v1 on the SAME open mobile WebSocket!
	rbResp, err := http.Post(ts.URL+"/api/v1/sessions/"+sess.ID+"/rollback", "application/json",
		bytes.NewBufferString(`{"revision":1}`))
	if err != nil {
		t.Fatalf("POST rollback failed: %v", err)
	}
	if rbResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on rollback, got %d", rbResp.StatusCode)
	}
	rbResp.Body.Close()

	rolledBack := waitForFrame(func(f *protocol.FrameState) bool {
		return f.Revision == 1 && f.Theme == nil
	}, "in-place rollback to v1 baseline")
	if rolledBack.Revision != 1 {
		t.Fatalf("expected revision 1 after rollback, got %d", rolledBack.Revision)
	}
}

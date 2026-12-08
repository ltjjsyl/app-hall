package controlplane

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

func TestLiveKitJWTSignAndVerify(t *testing.T) {
	now := time.Unix(1765000000, 0)
	secret := "super-secret-livekit-key-2026"
	claims := LiveKitClaims{
		Subject:   "mobile-user-01",
		JwtID:     "ses-123-mobile-user-01",
		IssuedAt:  now.Unix(),
		NotBefore: now.Unix() - 5,
		Expires:   now.Add(20 * time.Minute).Unix(),
		Video: LiveKitVideoGrant{
			RoomJoin:       true,
			Room:           "room-ses-123",
			CanPublish:     false,
			CanSubscribe:   true,
			CanPublishData: true,
		},
	}

	tok, err := SignLiveKitToken("APPHALL_KEY", secret, claims)
	if err != nil {
		t.Fatalf("SignLiveKitToken failed: %v", err)
	}

	got, err := VerifyLiveKitToken(tok, secret, now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("VerifyLiveKitToken failed: %v", err)
	}
	if got.Issuer != "APPHALL_KEY" || got.Video.Room != "room-ses-123" || !got.Video.CanPublishData || got.Video.CanPublish {
		t.Fatalf("unexpected decoded claims: %+v", got)
	}

	if _, err := VerifyLiveKitToken(tok, "wrong-secret", now); err == nil {
		t.Fatalf("expected signature verification error with wrong secret")
	}
	if _, err := VerifyLiveKitToken(tok, secret, now.Add(25*time.Minute)); err == nil {
		t.Fatalf("expected expiration error after 25 minutes")
	}
}

func TestBuildRunDecouplingLifecycle(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SeedDemoArtifacts = false
	store := NewControlStore(cfg)
	now := time.Now()

	store.RegisterOrHeartbeatWorker(protocol.WorkerNode{
		ID:            "mac-m4pro-01",
		Hostname:      "mac-mini-lab-01.local",
		Chip:          "Apple M4 Pro",
		MemoryGB:      64,
		MaxBuildSlots: 1,
		MaxIOSSlots:   8,
		MaxMacOSSlots: 2,
	}, now)

	build := store.CreateBuild(protocol.BuildRequest{
		AppName:      "SwiftNote iOS",
		Platform:     protocol.PlatformIOS,
		Scheme:       "SwiftNote",
		UseWarmCache: true,
	}, "http://localhost:8090", now)

	poll, err := store.PollWorkerTasks("mac-m4pro-01", now)
	if err != nil || poll.BuildTask == nil {
		t.Fatalf("expected build task dispatched, got err=%v poll=%+v", err, poll)
	}

	workers := store.ListWorkers(now)
	if workers[0].ActiveBuildSlots != 1 || workers[0].ActiveIOSSlots != 0 {
		t.Fatalf("expected 1 active build slot & 0 runtime slots during compile, got %+v", workers[0])
	}

	// Finish build: build slot MUST immediately drop to 0 while runtime slots stay 0!
	_, err = store.UpdateBuildProgress(protocol.BuildProgressUpdate{
		BuildID:         build.ID,
		WorkerID:        "mac-m4pro-01",
		Status:          protocol.BuildReady,
		ArtifactURI:     "s3://artifacts/SwiftNote.app.zip",
		ArtifactSizeMB:  19.5,
		TotalDurationMs: 11800,
	}, now.Add(12*time.Second))
	if err != nil {
		t.Fatalf("UpdateBuildProgress failed: %v", err)
	}

	workers = store.ListWorkers(now.Add(12 * time.Second))
	if workers[0].ActiveBuildSlots != 0 {
		t.Fatalf("expected build slot released immediately upon BuildReady, got ActiveBuildSlots=%d", workers[0].ActiveBuildSlots)
	}
	if workers[0].ActiveIOSSlots != 0 {
		t.Fatalf("expected 0 runtime iOS slots before mobile user opens preview, got %d", workers[0].ActiveIOSSlots)
	}
}

func TestAppleSLAMaxTwoMacOSVMsEnforcement(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SeedDemoArtifacts = true
	store := NewControlStore(cfg)
	now := time.Now()

	// Attempt to register a host claiming 10 macOS VM slots -> must be clamped to 2 per Apple SLA!
	reg := store.RegisterOrHeartbeatWorker(protocol.WorkerNode{
		ID:            "mac-studio-01",
		Hostname:      "mac-studio-01.local",
		MaxIOSSlots:   6,
		MaxMacOSSlots: 10,
	}, now)
	if reg.MaxMacOSSlots != protocol.AppleSLAMaxMacOSVMsPerHost {
		t.Fatalf("expected MaxMacOSSlots clamped to %d, got %d", protocol.AppleSLAMaxMacOSVMsPerHost, reg.MaxMacOSSlots)
	}

	s1, err := store.CreateSession("bld-mac-deskflow", now)
	if err != nil {
		t.Fatalf("macOS VM session 1 failed: %v", err)
	}
	s2, err := store.CreateSession("bld-mac-deskflow", now)
	if err != nil {
		t.Fatalf("macOS VM session 2 failed: %v", err)
	}
	if s1.SandboxID == s2.SandboxID {
		t.Fatalf("expected isolated Tart VM IDs, got identical %s", s1.SandboxID)
	}

	// 3rd concurrent macOS VM on single physical Mac MUST be rejected
	if _, err := store.CreateSession("bld-mac-deskflow", now); err != ErrNoCapacity {
		t.Fatalf("expected ErrNoCapacity on 3rd macOS VM per physical host, got %v", err)
	}

	// Meanwhile, an iOS Simulator session on the same Mac host MUST still succeed
	if _, err := store.CreateSession("bld-ios-finpulse", now); err != nil {
		t.Fatalf("expected iOS simulator session to succeed while macOS VM slots are full, got %v", err)
	}

	// Terminate s1 -> frees 1 macOS VM slot and queues Tart VM destruction
	if _, err := store.TerminateSession(s1.ID, "test_cleanup", now); err != nil {
		t.Fatalf("TerminateSession failed: %v", err)
	}
	poll, err := store.PollWorkerTasks("mac-studio-01", now)
	if err != nil || len(poll.StopSandboxes) != 1 || poll.StopSandboxes[0] != s1.SandboxID {
		t.Fatalf("expected Tart VM %s queued in StopSandboxes, got %+v", s1.SandboxID, poll.StopSandboxes)
	}

	// Now a new macOS VM session can be allocated again
	if _, err := store.CreateSession("bld-mac-deskflow", now); err != nil {
		t.Fatalf("expected macOS VM allocation to succeed after freeing slot, got %v", err)
	}
}

func TestWebSocketRelayAndIdleReaper(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DefaultIdleSec = 30
	cfg.WebDir = ""
	srv := NewServer(cfg, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	now := time.Now()
	srv.Store().RegisterOrHeartbeatWorker(protocol.WorkerNode{
		ID:            "mac-m4-relay",
		MaxIOSSlots:   4,
		MaxMacOSSlots: 2,
	}, now)

	// Create session over HTTP API
	reqBody := bytes.NewBufferString(`{"build_id":"bld-mac-deskflow"}`)
	resp, err := http.Post(ts.URL+"/api/v1/sessions", "application/json", reqBody)
	if err != nil {
		t.Fatalf("POST /api/v1/sessions failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
	var sess protocol.PreviewSession
	if err := json.NewDecoder(resp.Body).Decode(&sess); err != nil {
		t.Fatalf("decode session: %v", err)
	}

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http") + sess.RelayWSPath
	workerWS, err := DialWebSocket(wsBase + "?role=worker")
	if err != nil {
		t.Fatalf("worker DialWebSocket failed: %v", err)
	}
	defer workerWS.Close()

	viewerWS, err := DialWebSocket(wsBase + "?role=viewer")
	if err != nil {
		t.Fatalf("viewer DialWebSocket failed: %v", err)
	}
	defer viewerWS.Close()

	// Worker sends initial FrameState -> Viewer receives it
	err = workerWS.WriteJSON(protocol.WSMessage{
		Type: "frame_state",
		Frame: &protocol.FrameState{
			SessionID: sess.ID,
			Platform:  protocol.PlatformMacOS,
			Seq:       1,
			CursorX:   0.5,
			CursorY:   0.5,
		},
	})
	if err != nil {
		t.Fatalf("worker WriteJSON failed: %v", err)
	}

	var viewerMsg protocol.WSMessage
	for {
		if err := viewerWS.ReadJSON(&viewerMsg); err != nil {
			t.Fatalf("viewer ReadJSON failed: %v", err)
		}
		if viewerMsg.Type == "frame_state" {
			break
		}
	}
	if viewerMsg.Frame == nil || viewerMsg.Frame.Seq != 1 {
		t.Fatalf("unexpected viewer frame: %+v", viewerMsg)
	}

	// Viewer sends virtual trackpad relative move -> Worker receives it
	err = viewerWS.WriteJSON(protocol.WSMessage{
		Type: "hid_event",
		HID: &protocol.HIDEvent{
			Seq:  7,
			Type: protocol.HIDMouseMoveRel,
			DX:   0.12,
			DY:   -0.08,
		},
	})
	if err != nil {
		t.Fatalf("viewer WriteJSON failed: %v", err)
	}

	var workerMsg protocol.WSMessage
	if err := workerWS.ReadJSON(&workerMsg); err != nil {
		t.Fatalf("worker ReadJSON failed: %v", err)
	}
	if workerMsg.HID == nil || workerMsg.HID.Type != protocol.HIDMouseMoveRel || workerMsg.HID.Seq != 7 {
		t.Fatalf("unexpected worker HID message: %+v", workerMsg)
	}

	// Verify idle reaper reclaims session after 31s of inactivity
	reaped := srv.Store().ReapExpiredSessions(time.Now().Add(35 * time.Second))
	if len(reaped) != 1 || reaped[0] != sess.ID {
		t.Fatalf("expected session %s reaped after idle timeout, got %v", sess.ID, reaped)
	}
}

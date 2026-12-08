package macworker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	controlplane "github.com/ltjjsyl/app-hall/apple-cloud-preview/control-plane"
	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

// AgentConfig configures a Mac Worker node daemon.
type AgentConfig struct {
	ControlPlaneURL string
	WorkerNode      protocol.WorkerNode
	PollInterval    time.Duration
	SimulatedBuildDelay time.Duration
	Darwin          DarwinToolchainConfig
}

func DefaultAgentConfig() AgentConfig {
	return AgentConfig{
		ControlPlaneURL: "http://localhost:8090",
		WorkerNode: protocol.WorkerNode{
			ID:            "mac-m4pro-node-01",
			Hostname:      "mac-mini-m4pro-01.apphall.internal",
			Chip:          "Apple M4 Pro (14-Core CPU / 20-Core GPU)",
			MemoryGB:      64,
			XcodeVersion:  "16.2",
			Mode:          "simulated",
			MaxBuildSlots: 2,
			MaxIOSSlots:   8,
			WarmIOSPool:   4,
			MaxMacOSSlots: protocol.AppleSLAMaxMacOSVMsPerHost,
			WarmMacOSPool: 2,
		},
		PollInterval:        400 * time.Millisecond,
		SimulatedBuildDelay: 350 * time.Millisecond,
		Darwin:              DefaultDarwinToolchainConfig(),
	}
}

// Agent runs on each Apple Silicon Mac node (or in simulated mode for Linux/CI verification).
type Agent struct {
	cfg        AgentConfig
	httpClient *http.Client
	mu         sync.Mutex
	cancels    map[string]context.CancelFunc // sandboxID -> cancel func
}

func NewAgent(cfg AgentConfig) *Agent {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 400 * time.Millisecond
	}
	if cfg.SimulatedBuildDelay <= 0 {
		cfg.SimulatedBuildDelay = 350 * time.Millisecond
	}
	return &Agent{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		cancels: make(map[string]context.CancelFunc),
	}
}

// Run registers the worker with Control Plane and enters the task polling & heartbeat loop.
func (a *Agent) Run(ctx context.Context) error {
	if err := a.register(); err != nil {
		log.Printf("[mac-worker %s] initial registration warning (will retry): %v", a.cfg.WorkerNode.ID, err)
	}

	pollTicker := time.NewTicker(a.cfg.PollInterval)
	hbTicker := time.NewTicker(5 * time.Second)
	defer pollTicker.Stop()
	defer hbTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			a.stopAllSandboxes()
			return nil
		case <-hbTicker.C:
			_ = a.register()
		case <-pollTicker.C:
			a.pollOnce(ctx)
		}
	}
}

func (a *Agent) register() error {
	data, err := json.Marshal(a.cfg.WorkerNode)
	if err != nil {
		return err
	}
	resp, err := a.httpClient.Post(
		strings.TrimRight(a.cfg.ControlPlaneURL, "/")+"/api/v1/workers/register",
		"application/json",
		bytes.NewReader(data),
	)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("register returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (a *Agent) pollOnce(ctx context.Context) {
	url := fmt.Sprintf("%s/api/v1/workers/%s/poll",
		strings.TrimRight(a.cfg.ControlPlaneURL, "/"),
		a.cfg.WorkerNode.ID,
	)
	resp, err := a.httpClient.Post(url, "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_ = a.register()
		return
	}
	if resp.StatusCode >= 300 {
		return
	}

	var tasks protocol.WorkerPollResponse
	if err := json.NewDecoder(resp.Body).Decode(&tasks); err != nil {
		return
	}

	for _, sbID := range tasks.StopSandboxes {
		a.teardownSandbox(sbID)
	}
	if tasks.SessionTask != nil {
		sess := *tasks.SessionTask
		go a.runPreviewSession(ctx, sess)
	}
	if tasks.BuildTask != nil {
		job := *tasks.BuildTask
		go a.executeBuild(ctx, job)
	}
}

func (a *Agent) executeBuild(ctx context.Context, job protocol.BuildJob) {
	start := time.Now()
	jobDir := filepath.Join(a.cfg.Darwin.WorkspaceRoot, job.ID)
	derivedDir := filepath.Join(jobDir, "DerivedData")
	warmDir := filepath.Join(a.cfg.Darwin.WarmCacheRoot, job.Scheme)

	cowCmd := BuildAPFSCoWCloneCommand(warmDir, jobDir)
	xcodeCmd := BuildXcodebuildCommand(job, derivedDir, a.cfg.Darwin.CompilationCacheDir)

	if a.cfg.WorkerNode.Mode == "darwin" {
		a.executeDarwinBuild(ctx, job, cowCmd, xcodeCmd, derivedDir, start)
		return
	}

	// Simulated fast-build pipeline demonstrating exact APFS CoW + zero-signing xcodebuild stages
	stepDelay := a.cfg.SimulatedBuildDelay

	_ = a.reportBuildProgress(protocol.BuildProgressUpdate{
		BuildID:  job.ID,
		WorkerID: a.cfg.WorkerNode.ID,
		Status:   protocol.BuildCloningCoW,
		LogLine:  fmt.Sprintf("[apfs-cow] Executing: %s", strings.Join(cowCmd, " ")),
	})

	select {
	case <-ctx.Done():
		return
	case <-time.After(stepDelay):
	}

	_ = a.reportBuildProgress(protocol.BuildProgressUpdate{
		BuildID:  job.ID,
		WorkerID: a.cfg.WorkerNode.ID,
		Status:   protocol.BuildCompiling,
		StageMetric: &protocol.BuildStageMetric{
			Stage:      protocol.BuildCloningCoW,
			DurationMs: 118,
			Detail:     "APFS cp -c zero-copy warm DerivedData cloned in 118ms",
		},
		LogLine: fmt.Sprintf("[xcodebuild] Executing: %s", strings.Join(xcodeCmd, " ")),
	})

	select {
	case <-ctx.Done():
		return
	case <-time.After(stepDelay * 2):
	}

	_ = a.reportBuildProgress(protocol.BuildProgressUpdate{
		BuildID:  job.ID,
		WorkerID: a.cfg.WorkerNode.ID,
		Status:   protocol.BuildUploadingArtifact,
		StageMetric: &protocol.BuildStageMetric{
			Stage:      protocol.BuildCompiling,
			DurationMs: 11420,
			Detail:     "Xcode 16.2 Compilation Cache hit (92%) • Zero-Sign arm64 build succeeded",
		},
		LogLine: fmt.Sprintf("[artifact] Compressing %s -> internal S3/MinIO store", ArtifactOutputPath(derivedDir, job.AppName, job.Platform)),
	})

	select {
	case <-ctx.Done():
		return
	case <-time.After(stepDelay):
	}

	sizeMB := 26.8
	if job.Platform == protocol.PlatformMacOS {
		sizeMB = 39.4
	}
	_ = a.reportBuildProgress(protocol.BuildProgressUpdate{
		BuildID:  job.ID,
		WorkerID: a.cfg.WorkerNode.ID,
		Status:   protocol.BuildReady,
		StageMetric: &protocol.BuildStageMetric{
			Stage:      protocol.BuildUploadingArtifact,
			DurationMs: 980,
			Detail:     "Artifact stored & Mac build slot immediately released (0 runtime slots occupied)",
		},
		ArtifactURI:     fmt.Sprintf("s3://apphall-artifacts/%s/%s/%s-arm64.app.zip", job.Platform, job.ID, job.Scheme),
		ArtifactSizeMB:  sizeMB,
		CacheHitRatio:   0.92,
		TotalDurationMs: 12518,
		LogLine:         fmt.Sprintf("[decoupled] Build %s READY (%.1f MB). Waiting for on-demand mobile scan.", job.ID, sizeMB),
	})
}

func (a *Agent) executeDarwinBuild(ctx context.Context, job protocol.BuildJob, cowCmd, xcodeCmd []string, derivedDir string, start time.Time) {
	t0 := time.Now()
	if job.UseWarmCache && len(cowCmd) > 1 {
		_ = exec.CommandContext(ctx, cowCmd[0], cowCmd[1:]...).Run()
	}
	cowMs := time.Since(t0).Milliseconds()
	_ = a.reportBuildProgress(protocol.BuildProgressUpdate{
		BuildID:  job.ID,
		WorkerID: a.cfg.WorkerNode.ID,
		Status:   protocol.BuildCompiling,
		StageMetric: &protocol.BuildStageMetric{
			Stage:      protocol.BuildCloningCoW,
			DurationMs: cowMs,
			Detail:     "APFS cp -c warm workspace prepared",
		},
		LogLine: fmt.Sprintf("[darwin] %s", strings.Join(xcodeCmd, " ")),
	})

	tCompile := time.Now()
	cmd := exec.CommandContext(ctx, xcodeCmd[0], xcodeCmd[1:]...)
	out, err := cmd.CombinedOutput()
	compileMs := time.Since(tCompile).Milliseconds()
	if err != nil {
		_ = a.reportBuildProgress(protocol.BuildProgressUpdate{
			BuildID:  job.ID,
			WorkerID: a.cfg.WorkerNode.ID,
			Status:   protocol.BuildFailed,
			LogLine:  fmt.Sprintf("[xcodebuild error] %v: %s", err, string(out)),
		})
		return
	}

	appPath := ArtifactOutputPath(derivedDir, job.Scheme, job.Platform)
	_ = a.reportBuildProgress(protocol.BuildProgressUpdate{
		BuildID:  job.ID,
		WorkerID: a.cfg.WorkerNode.ID,
		Status:   protocol.BuildReady,
		StageMetric: &protocol.BuildStageMetric{
			Stage:      protocol.BuildCompiling,
			DurationMs: compileMs,
			Detail:     "Native arm64 xcodebuild completed",
		},
		ArtifactURI:     "file://" + appPath,
		ArtifactSizeMB:  32.0,
		TotalDurationMs: time.Since(start).Milliseconds(),
		LogLine:         fmt.Sprintf("[darwin] Built %s in %dms", appPath, time.Since(start).Milliseconds()),
	})
}

func (a *Agent) reportBuildProgress(upd protocol.BuildProgressUpdate) error {
	data, err := json.Marshal(upd)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/api/v1/builds/%s/progress",
		strings.TrimRight(a.cfg.ControlPlaneURL, "/"),
		upd.BuildID,
	)
	resp, err := a.httpClient.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

func (a *Agent) runPreviewSession(parentCtx context.Context, sess protocol.PreviewSession) {
	ctx, cancel := context.WithCancel(parentCtx)
	a.mu.Lock()
	a.cancels[sess.SandboxID] = cancel
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		delete(a.cancels, sess.SandboxID)
		a.mu.Unlock()
	}()

	wsBase := "ws" + strings.TrimPrefix(strings.TrimRight(a.cfg.ControlPlaneURL, "/"), "http")
	wsURL := wsBase + sess.RelayWSPath + "?role=worker"

	ws, err := controlplane.DialWebSocket(wsURL)
	if err != nil {
		log.Printf("[mac-worker] failed to connect streamer ws for session %s: %v", sess.ID, err)
		return
	}
	defer ws.Close()

	go func() {
		<-ctx.Done()
		_ = ws.Close()
	}()

	sandbox := NewSimulatedSandbox(sess)

	// Send boot telemetry & initial frame state immediately (<50ms boot perceived on mobile!)
	bootMsg := fmt.Sprintf("%s [Sandbox.Boot] Mounted %s in isolated %s (%s)",
		time.Now().Format("15:04:05.000"), sess.AppName, sess.IsolationType, sess.SandboxID)
	_ = ws.WriteJSON(protocol.WSMessage{
		Type:    "console_log",
		LogLine: bootMsg,
	})

	streamInfo := fmt.Sprintf("%s [ScreenCaptureKit] Zero-copy IOSurface -> VideoToolbox H.264 (Zero-B, 60fps) -> LiveKit room %s",
		time.Now().Format("15:04:05.000"), sess.LiveKitRoom)
	_ = ws.WriteJSON(protocol.WSMessage{
		Type:    "console_log",
		LogLine: streamInfo,
	})

	initFrame := sandbox.Snapshot(0)
	_ = ws.WriteJSON(protocol.WSMessage{
		Type:  "frame_state",
		Frame: &initFrame,
	})

	// Periodic subtle frame refresh (keeps live clock & telemetry pulsing on mobile viewer)
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				f := sandbox.Snapshot(0)
				if err := ws.WriteJSON(protocol.WSMessage{Type: "frame_state", Frame: &f}); err != nil {
					return
				}
			}
		}
	}()

	// Receive reverse-control HID events from mobile viewer via WebRTC DataChannel / WS Relay
	for {
		var msg protocol.WSMessage
		if err := ws.ReadJSON(&msg); err != nil {
			return
		}
		if msg.Type == "session_event" {
			return
		}
		if msg.Type == "hid_event" && msg.HID != nil {
			updatedFrame, logLine := sandbox.HandleHID(*msg.HID)
			_ = ws.WriteJSON(protocol.WSMessage{
				Type:  "frame_state",
				Frame: &updatedFrame,
			})
			if logLine != "" {
				_ = ws.WriteJSON(protocol.WSMessage{
					Type:    "console_log",
					LogLine: logLine,
				})
			}
		}
	}
}

func (a *Agent) teardownSandbox(sandboxID string) {
	a.mu.Lock()
	cancel, ok := a.cancels[sandboxID]
	delete(a.cancels, sandboxID)
	a.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}

	if a.cfg.WorkerNode.Mode == "darwin" {
		if strings.HasPrefix(sandboxID, "tart-vm-") {
			plan := BuildTartLifecycleCommands(a.cfg.Darwin.TartGoldenImage, sandboxID, 1280, 800)
			_ = exec.Command(plan.StopCmd[0], plan.StopCmd[1:]...).Run()
			_ = exec.Command(plan.DeleteCmd[0], plan.DeleteCmd[1:]...).Run()
		} else {
			plan := BuildSimctlLifecycleCommands(a.cfg.Darwin.BaseSimulatorUDID, sandboxID, "", "")
			_ = exec.Command(plan.DeleteCmd[0], plan.DeleteCmd[1:]...).Run()
		}
	}
	log.Printf("[mac-worker %s] destroyed ephemeral sandbox %s", a.cfg.WorkerNode.ID, sandboxID)
}

func (a *Agent) stopAllSandboxes() {
	a.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(a.cancels))
	for _, c := range a.cancels {
		cancels = append(cancels, c)
	}
	a.cancels = make(map[string]context.CancelFunc)
	a.mu.Unlock()

	for _, c := range cancels {
		c()
	}
}

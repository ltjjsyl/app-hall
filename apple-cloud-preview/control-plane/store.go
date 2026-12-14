package controlplane

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/coder-agent"
	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

var (
	ErrNotFound      = errors.New("resource not found")
	ErrBuildNotReady = errors.New("build artifact is not ready yet")
	ErrNoCapacity    = errors.New("no available Apple Silicon Mac slots for requested platform")
)

// Config holds Control Plane runtime configuration.
type Config struct {
	ListenAddr        string
	PublicBaseURL     string
	LiveKitURL        string
	LiveKitAPIKey     string
	LiveKitAPISecret  string
	DefaultIdleSec    int
	DefaultMaxDurSec  int
	WorkerStaleAfter  time.Duration
	WebDir            string
	SeedDemoArtifacts bool
	CoderConfig       *coderagent.Config
}

// DefaultConfig returns production-sensible defaults.
func DefaultConfig() Config {
	return Config{
		ListenAddr:        ":8090",
		PublicBaseURL:     "http://localhost:8090",
		LiveKitURL:        "ws://localhost:7880",
		LiveKitAPIKey:     "APPHALL_LK_KEY",
		LiveKitAPISecret:  "apphall_livekit_secret_2026_cloud_preview",
		DefaultIdleSec:    180,
		DefaultMaxDurSec:  1200,
		WorkerStaleAfter:  30 * time.Second,
		WebDir:            "./web",
		SeedDemoArtifacts: true,
	}
}

// ControlStore coordinates workers, decoupled builds, on-demand preview sessions, and closed-loop AI iterations.
type ControlStore struct {
	mu                 sync.Mutex
	cfg                Config
	coder              *coderagent.Engine
	workers            map[string]*protocol.WorkerNode
	builds             map[string]*protocol.BuildJob
	buildOrder         []string
	sessions           map[string]*protocol.PreviewSession
	dispatchedSessions map[string]bool
	stopQueue          map[string][]string
	hotReloadQueue     map[string][]protocol.HotReloadTask
	rooms              map[string]*SessionRelayRoom
	feedbacks          map[string]*protocol.FeedbackTask
	feedbackOrder      []string
	revisions          map[string][]protocol.RevisionEntry // keyed by root/app build family ID
}

func NewControlStore(cfg Config) *ControlStore {
	if cfg.DefaultIdleSec <= 0 {
		cfg.DefaultIdleSec = 180
	}
	if cfg.DefaultMaxDurSec <= 0 {
		cfg.DefaultMaxDurSec = 1200
	}
	if cfg.WorkerStaleAfter <= 0 {
		cfg.WorkerStaleAfter = 30 * time.Second
	}
	if cfg.LiveKitAPIKey == "" {
		cfg.LiveKitAPIKey = "APPHALL_LK_KEY"
	}
	if cfg.LiveKitAPISecret == "" {
		cfg.LiveKitAPISecret = "apphall_livekit_secret_2026_cloud_preview"
	}
	coderCfg := coderagent.DefaultConfig()
	if cfg.CoderConfig != nil {
		coderCfg = *cfg.CoderConfig
	}

	s := &ControlStore{
		cfg:                cfg,
		coder:              coderagent.NewEngine(coderCfg),
		workers:            make(map[string]*protocol.WorkerNode),
		builds:             make(map[string]*protocol.BuildJob),
		sessions:           make(map[string]*protocol.PreviewSession),
		dispatchedSessions: make(map[string]bool),
		stopQueue:          make(map[string][]string),
		hotReloadQueue:     make(map[string][]protocol.HotReloadTask),
		rooms:              make(map[string]*SessionRelayRoom),
		feedbacks:          make(map[string]*protocol.FeedbackTask),
		revisions:          make(map[string][]protocol.RevisionEntry),
	}
	if cfg.SeedDemoArtifacts {
		s.seedReadyTemplates()
	}
	return s
}

func shortID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

// seedReadyTemplates creates two pre-built decoupled artifacts (one iOS SwiftUI app, one macOS Desktop app)
// so mobile preview can be verified immediately upon opening the console, while new builds can also be triggered live.
func (s *ControlStore) seedReadyTemplates() {
	now := time.Now()
	iosBuild := &protocol.BuildJob{
		ID:              "bld-ios-finpulse",
		AppName:         "FinPulse iOS",
		BundleID:        "com.apphall.finpulse.ios",
		Platform:        protocol.PlatformIOS,
		RepoURL:         "https://github.com/ltjjsyl/finpulse-ios.git",
		Branch:          "main",
		Scheme:          "FinPulseApp",
		TargetDevice:    "iPhone 16 Pro (iOS 18.2)",
		XcodeVersion:    "16.2",
		UseWarmCache:    true,
		Status:          protocol.BuildReady,
		BuildSlotActive: false, // Decoupled: 0 runtime/build slots occupied while idle!
		ArtifactURI:     "s3://apphall-artifacts/ios/bld-ios-finpulse/FinPulseApp-arm64-sim.app.zip",
		ArtifactSizeMB:  28.4,
		CacheHitRatio:   0.94,
		TotalDurationMs: 14200,
		Stages: []protocol.BuildStageMetric{
			{Stage: protocol.BuildCloningCoW, DurationMs: 110, Detail: "APFS cp -c warm DerivedData clone (4.2 GB zero-copy)"},
			{Stage: protocol.BuildCompiling, DurationMs: 12840, Detail: "xcodebuild arm64 iphonesimulator CODE_SIGNING_ALLOWED=NO (94% cache hit)"},
			{Stage: protocol.BuildUploadingArtifact, DurationMs: 1250, Detail: "Uploaded FinPulseApp.app.zip to internal MinIO store & released build slot"},
		},
		Logs: []string{
			"[fast-build] APFS Copy-on-Write cloned /Volumes/FastNVMe/WarmCache/FinPulse -> job workspace in 110ms",
			"[xcodebuild] Building target FinPulseApp (arm64-apple-ios18.2-simulator) with Compilation Cache ON",
			"[xcodebuild] Code signing disabled for simulator verification (CODE_SIGNING_ALLOWED=NO)",
			"[artifact] Packaged FinPulseApp.app.zip (28.4 MB) -> build node slot released immediately",
		},
		PreviewURL: s.cfg.PublicBaseURL + "/m.html?build=bld-ios-finpulse",
		CreatedAt:  now.Add(-5 * time.Minute),
		UpdatedAt:  now.Add(-4 * time.Minute),
	}

	macBuild := &protocol.BuildJob{
		ID:              "bld-mac-deskflow",
		AppName:         "DeskFlow Studio",
		BundleID:        "com.apphall.deskflow.macos",
		Platform:        protocol.PlatformMacOS,
		RepoURL:         "https://github.com/ltjjsyl/deskflow-macos.git",
		Branch:          "feat/sequoia-canvas",
		Scheme:          "DeskFlowMac",
		TargetDevice:    "macOS 15 Sequoia VM (1280×800 HiDPI)",
		XcodeVersion:    "16.2",
		UseWarmCache:    true,
		Status:          protocol.BuildReady,
		BuildSlotActive: false,
		ArtifactURI:     "s3://apphall-artifacts/macos/bld-mac-deskflow/DeskFlowStudio-arm64.app.zip",
		ArtifactSizeMB:  41.8,
		CacheHitRatio:   0.91,
		TotalDurationMs: 19600,
		Stages: []protocol.BuildStageMetric{
			{Stage: protocol.BuildCloningCoW, DurationMs: 135, Detail: "APFS cp -c warm DerivedData clone (6.1 GB zero-copy)"},
			{Stage: protocol.BuildCompiling, DurationMs: 17900, Detail: "xcodebuild platform=macOS,arch=arm64 CODE_SIGN_IDENTITY=\"-\" (Ad-Hoc)"},
			{Stage: protocol.BuildUploadingArtifact, DurationMs: 1565, Detail: "Uploaded DeskFlowStudio.app.zip & released build slot"},
		},
		Logs: []string{
			"[fast-build] APFS Copy-on-Write cloned /Volumes/FastNVMe/WarmCache/DeskFlowMac in 135ms",
			"[xcodebuild] Compiling SwiftUI + AppKit modules for arm64-apple-macos15.0 (Ad-Hoc local signature '-')",
			"[artifact] Packaged DeskFlowStudio.app.zip (41.8 MB) -> ready for Tart VM Kiosk sandbox mount",
		},
		PreviewURL: s.cfg.PublicBaseURL + "/m.html?build=bld-mac-deskflow",
		CreatedAt:  now.Add(-3 * time.Minute),
		UpdatedAt:  now.Add(-2 * time.Minute),
	}

	s.builds[iosBuild.ID] = iosBuild
	s.builds[macBuild.ID] = macBuild
	s.buildOrder = append(s.buildOrder, macBuild.ID, iosBuild.ID)
}

// RegisterOrHeartbeatWorker registers a physical Apple Silicon Mac worker or refreshes its heartbeat,
// strictly enforcing Apple's max-2 concurrent macOS VM SLA limit per physical host.
func (s *ControlStore) RegisterOrHeartbeatWorker(node protocol.WorkerNode, now time.Time) protocol.WorkerNode {
	s.mu.Lock()
	defer s.mu.Unlock()

	if node.MaxBuildSlots <= 0 {
		node.MaxBuildSlots = 2
	}
	if node.MaxIOSSlots <= 0 {
		node.MaxIOSSlots = 8
	}
	if node.MaxMacOSSlots <= 0 || node.MaxMacOSSlots > protocol.AppleSLAMaxMacOSVMsPerHost {
		node.MaxMacOSSlots = protocol.AppleSLAMaxMacOSVMsPerHost
	}

	existing, ok := s.workers[node.ID]
	if ok {
		existing.Hostname = node.Hostname
		existing.Chip = node.Chip
		existing.MemoryGB = node.MemoryGB
		existing.XcodeVersion = node.XcodeVersion
		existing.Mode = node.Mode
		existing.Address = node.Address
		existing.MaxBuildSlots = node.MaxBuildSlots
		existing.MaxIOSSlots = node.MaxIOSSlots
		existing.MaxMacOSSlots = node.MaxMacOSSlots
		existing.WarmIOSPool = node.WarmIOSPool
		existing.WarmMacOSPool = node.WarmMacOSPool
		existing.Healthy = true
		existing.LastHeartbeat = now
		return *existing
	}

	node.Healthy = true
	node.LastHeartbeat = now
	cp := node
	s.workers[node.ID] = &cp
	return cp
}

// ListWorkers returns all registered Mac nodes with up-to-date health flags.
func (s *ControlStore) ListWorkers(now time.Time) []protocol.WorkerNode {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]protocol.WorkerNode, 0, len(s.workers))
	for _, w := range s.workers {
		w.Healthy = now.Sub(w.LastHeartbeat) <= s.cfg.WorkerStaleAfter
		out = append(out, *w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// CreateBuild enqueues a new zero-signing iOS Simulator or macOS App build job.
func (s *ControlStore) CreateBuild(req protocol.BuildRequest, baseURL string, now time.Time) *protocol.BuildJob {
	s.mu.Lock()
	defer s.mu.Unlock()

	if req.Platform != protocol.PlatformMacOS {
		req.Platform = protocol.PlatformIOS
	}
	if req.AppName == "" {
		if req.Platform == protocol.PlatformMacOS {
			req.AppName = "Untitled Mac Studio"
		} else {
			req.AppName = "Untitled iOS App"
		}
	}
	if req.BundleID == "" {
		req.BundleID = "com.apphall.preview.app"
	}
	if req.Scheme == "" {
		req.Scheme = "AppPreview"
	}
	if req.Branch == "" {
		req.Branch = "main"
	}
	if req.XcodeVersion == "" {
		req.XcodeVersion = "16.2"
	}
	if req.TargetDevice == "" {
		if req.Platform == protocol.PlatformMacOS {
			req.TargetDevice = "macOS 15 Sequoia VM (1280×800 HiDPI)"
		} else {
			req.TargetDevice = "iPhone 16 Pro (iOS 18.2)"
		}
	}
	if baseURL == "" {
		baseURL = s.cfg.PublicBaseURL
	}

	id := shortID("bld")
	job := &protocol.BuildJob{
		ID:           id,
		AppName:      req.AppName,
		BundleID:     req.BundleID,
		Platform:     req.Platform,
		RepoURL:      req.RepoURL,
		Branch:       req.Branch,
		Scheme:       req.Scheme,
		TargetDevice: req.TargetDevice,
		XcodeVersion: req.XcodeVersion,
		UseWarmCache: req.UseWarmCache,
		Status:       protocol.BuildQueued,
		Logs:         []string{fmt.Sprintf("[scheduler] Build %s queued for %s (%s)", id, req.Platform, req.TargetDevice)},
		PreviewURL:   baseURL + "/m.html?build=" + id,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	s.builds[id] = job
	s.buildOrder = append([]string{id}, s.buildOrder...)
	cp := cloneBuild(job)
	return &cp
}

func cloneBuild(b *protocol.BuildJob) protocol.BuildJob {
	cp := *b
	cp.Logs = append([]string(nil), b.Logs...)
	cp.Stages = append([]protocol.BuildStageMetric(nil), b.Stages...)
	return cp
}

// GetBuild returns a copy of a build job by ID.
func (s *ControlStore) GetBuild(id string) (*protocol.BuildJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.builds[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := cloneBuild(b)
	return &cp, nil
}

// ListBuilds returns all build jobs ordered newest-first.
func (s *ControlStore) ListBuilds() []protocol.BuildJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.BuildJob, 0, len(s.buildOrder))
	for _, id := range s.buildOrder {
		if b, ok := s.builds[id]; ok {
			out = append(out, cloneBuild(b))
		}
	}
	return out
}

// PollWorkerTasks dispatches pending sandbox teardowns, booting preview sessions, or queued build jobs.
func (s *ControlStore) PollWorkerTasks(workerID string, now time.Time) (protocol.WorkerPollResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	w, ok := s.workers[workerID]
	if !ok {
		return protocol.WorkerPollResponse{}, ErrNotFound
	}
	w.Healthy = true
	w.LastHeartbeat = now

	var resp protocol.WorkerPollResponse

	// 1. Drain any sandboxes queued for immediate destruction (`simctl delete` / `tart delete`).
	if stops := s.stopQueue[workerID]; len(stops) > 0 {
		resp.StopSandboxes = append([]string(nil), stops...)
		delete(s.stopQueue, workerID)
	}

	// 1b. Drain any in-place hot-reload tasks for active preview sessions (zero-disconnect iteration!).
	if reloads := s.hotReloadQueue[workerID]; len(reloads) > 0 {
		resp.HotReloadTasks = append([]protocol.HotReloadTask(nil), reloads...)
		delete(s.hotReloadQueue, workerID)
	}

	// 2. Prioritize on-demand mobile preview sessions waiting to boot on this worker (<2s SLA).
	for _, sess := range s.sessions {
		if sess.WorkerID == workerID && sess.Status == protocol.SessionBooting && !s.dispatchedSessions[sess.ID] {
			s.dispatchedSessions[sess.ID] = true
			cp := *sess
			resp.SessionTask = &cp
			return resp, nil
		}
	}

	// 3. Dispatch oldest queued build if this worker has free build capacity.
	if w.ActiveBuildSlots < w.MaxBuildSlots {
		for i := len(s.buildOrder) - 1; i >= 0; i-- {
			job := s.builds[s.buildOrder[i]]
			if job != nil && job.Status == protocol.BuildQueued {
				job.Status = protocol.BuildCloningCoW
				job.AssignedWorker = workerID
				job.BuildSlotActive = true
				job.UpdatedAt = now
				w.ActiveBuildSlots++
				cp := cloneBuild(job)
				resp.BuildTask = &cp
				break
			}
		}
	}

	return resp, nil
}

// UpdateBuildProgress updates build status/logs and immediately frees the Mac build slot
// as soon as the artifact reaches BuildReady or BuildFailed (Build-Run Decoupling).
func (s *ControlStore) UpdateBuildProgress(upd protocol.BuildProgressUpdate, now time.Time) (*protocol.BuildJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, ok := s.builds[upd.BuildID]
	if !ok {
		return nil, ErrNotFound
	}

	if upd.Status != "" {
		job.Status = upd.Status
	}
	if upd.LogLine != "" {
		job.Logs = append(job.Logs, upd.LogLine)
	}
	if upd.StageMetric != nil {
		job.Stages = append(job.Stages, *upd.StageMetric)
	}
	if upd.ArtifactURI != "" {
		job.ArtifactURI = upd.ArtifactURI
	}
	if upd.ArtifactSizeMB > 0 {
		job.ArtifactSizeMB = upd.ArtifactSizeMB
	}
	if upd.CacheHitRatio > 0 {
		job.CacheHitRatio = upd.CacheHitRatio
	}
	if upd.TotalDurationMs > 0 {
		job.TotalDurationMs = upd.TotalDurationMs
	}
	job.UpdatedAt = now

	// Decouple build from runtime: release build slot immediately upon completion!
	if (job.Status == protocol.BuildReady || job.Status == protocol.BuildFailed) && job.BuildSlotActive {
		job.BuildSlotActive = false
		if w, exists := s.workers[job.AssignedWorker]; exists && w.ActiveBuildSlots > 0 {
			w.ActiveBuildSlots--
		}
	}

	cp := cloneBuild(job)
	return &cp, nil
}

// CreateSession allocates an isolated iOS Simulator or Tart macOS VM from the warm pool on demand
// when a user opens the preview on their phone.
func (s *ControlStore) CreateSession(buildID string, now time.Time) (*protocol.PreviewSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, ok := s.builds[buildID]
	if !ok {
		return nil, ErrNotFound
	}
	if job.Status != protocol.BuildReady {
		return nil, ErrBuildNotReady
	}

	// Select healthiest worker with available slot for the target platform.
	var chosen *protocol.WorkerNode
	bestScore := 1e9
	for _, w := range s.workers {
		if now.Sub(w.LastHeartbeat) > s.cfg.WorkerStaleAfter {
			continue
		}
		if job.Platform == protocol.PlatformMacOS {
			if w.ActiveMacOSSlots >= w.MaxMacOSSlots {
				continue
			}
			score := float64(w.ActiveMacOSSlots) / float64(w.MaxMacOSSlots)
			if score < bestScore {
				bestScore = score
				chosen = w
			}
		} else {
			if w.ActiveIOSSlots >= w.MaxIOSSlots {
				continue
			}
			score := float64(w.ActiveIOSSlots) / float64(w.MaxIOSSlots)
			if score < bestScore {
				bestScore = score
				chosen = w
			}
		}
	}

	if chosen == nil {
		return nil, ErrNoCapacity
	}

	sessID := shortID("ses")
	roomName := "room-" + sessID

	var sandboxID, isolation string
	var vw, vh int
	if job.Platform == protocol.PlatformMacOS {
		chosen.ActiveMacOSSlots++
		vw, vh = 1280, 800
		if chosen.Mode == protocol.WorkerModeSimbox {
			sandboxID = "simbox-vm-" + sessID
			isolation = "simbox-reims-kvm-vm"
		} else {
			sandboxID = "tart-vm-" + sessID
			isolation = "tart-virtualization-vm"
		}
	} else {
		chosen.ActiveIOSSlots++
		vw, vh = 393, 852
		if chosen.Mode == protocol.WorkerModeSimbox {
			sandboxID = "simbox-ios-" + sessID
			isolation = "simbox-x86sim-zero-vm"
		} else {
			sandboxID = "sim-udid-" + sessID
			isolation = "simctl-process-clone"
		}
	}

	exp := now.Add(time.Duration(s.cfg.DefaultMaxDurSec) * time.Second)
	viewerID := shortID("mobile")
	token, err := SignLiveKitToken(s.cfg.LiveKitAPIKey, s.cfg.LiveKitAPISecret, LiveKitClaims{
		Subject:   viewerID,
		JwtID:     sessID + "-" + viewerID,
		IssuedAt:  now.Unix(),
		NotBefore: now.Unix() - 5,
		Expires:   exp.Unix(),
		Name:      "Mobile Viewer",
		Video: LiveKitVideoGrant{
			RoomJoin:       true,
			Room:           roomName,
			CanPublish:     false,
			CanSubscribe:   true,
			CanPublishData: true, // Required for WebRTC DataChannel touch/trackpad control!
		},
	})
	if err != nil {
		return nil, fmt.Errorf("sign livekit token: %w", err)
	}

	sess := &protocol.PreviewSession{
		ID:             sessID,
		BuildID:        job.ID,
		AppName:        job.AppName,
		BundleID:       job.BundleID,
		Platform:       job.Platform,
		TargetDevice:   job.TargetDevice,
		WorkerID:       chosen.ID,
		SandboxID:      sandboxID,
		IsolationType:  isolation,
		Status:         protocol.SessionBooting,
		LiveKitURL:     s.cfg.LiveKitURL,
		LiveKitRoom:    roomName,
		LiveKitToken:   token,
		RelayWSPath:    "/api/v1/sessions/" + sessID + "/ws",
		ViewportWidth:  vw,
		ViewportHeight: vh,
		IdleTimeoutSec: s.cfg.DefaultIdleSec,
		MaxDurationSec: s.cfg.DefaultMaxDurSec,
		CreatedAt:      now,
		LastActiveAt:   now,
		ExpiresAt:      exp,
	}

	s.sessions[sessID] = sess
	s.rooms[sessID] = NewSessionRelayRoom(sessID)

	cp := *sess
	return &cp, nil
}

// MarkSessionStreaming transitions a session from booting to streaming when the Mac streamer attaches.
func (s *ControlStore) MarkSessionStreaming(sessionID string, now time.Time) (*protocol.PreviewSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil, ErrNotFound
	}
	if sess.Status == protocol.SessionTerminated {
		return nil, errors.New("session already terminated")
	}
	sess.Status = protocol.SessionStreaming
	sess.LastActiveAt = now
	cp := *sess
	return &cp, nil
}

// TouchSession refreshes LastActiveAt when the mobile user interacts with the screen.
func (s *ControlStore) TouchSession(sessionID string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; ok && sess.Status != protocol.SessionTerminated {
		sess.LastActiveAt = now
	}
}

// GetSession returns session metadata by ID.
func (s *ControlStore) GetSession(sessionID string) (*protocol.PreviewSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *sess
	return &cp, nil
}

// ListSessions returns active and historical preview sessions.
func (s *ControlStore) ListSessions() []protocol.PreviewSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.PreviewSession, 0, len(s.sessions))
	for _, sess := range s.sessions {
		out = append(out, *sess)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// GetRelayRoom fetches the WebSocket relay room for a session.
func (s *ControlStore) GetRelayRoom(sessionID string) (*SessionRelayRoom, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rooms[sessionID]
	return r, ok
}

// TerminateSession immediately releases the Mac worker's runtime slot and schedules sandbox destruction.
func (s *ControlStore) TerminateSession(sessionID, reason string, now time.Time) (*protocol.PreviewSession, error) {
	s.mu.Lock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	if sess.Status == protocol.SessionTerminated {
		cp := *sess
		s.mu.Unlock()
		return &cp, nil
	}

	sess.Status = protocol.SessionTerminated
	sess.TerminateReason = reason
	sess.LastActiveAt = now

	if w, exists := s.workers[sess.WorkerID]; exists {
		if sess.Platform == protocol.PlatformMacOS {
			if w.ActiveMacOSSlots > 0 {
				w.ActiveMacOSSlots--
			}
		} else {
			if w.ActiveIOSSlots > 0 {
				w.ActiveIOSSlots--
			}
		}
		s.stopQueue[w.ID] = append(s.stopQueue[w.ID], sess.SandboxID)
	}

	room := s.rooms[sessionID]
	delete(s.rooms, sessionID)
	cp := *sess
	s.mu.Unlock()

	if room != nil {
		room.CloseAll(reason)
	}
	return &cp, nil
}

// ReapExpiredSessions scans active sessions and reclaims those exceeding idle timeout or max duration.
func (s *ControlStore) ReapExpiredSessions(now time.Time) []string {
	s.mu.Lock()
	type expiredItem struct {
		id     string
		reason string
	}
	var expired []expiredItem
	for id, sess := range s.sessions {
		if sess.Status == protocol.SessionTerminated {
			continue
		}
		if now.After(sess.ExpiresAt) {
			expired = append(expired, expiredItem{id: id, reason: "max_session_duration_reached"})
			continue
		}
		idleLimit := time.Duration(sess.IdleTimeoutSec) * time.Second
		if now.Sub(sess.LastActiveAt) > idleLimit {
			expired = append(expired, expiredItem{id: id, reason: "idle_timeout_reclaimed"})
		}
	}
	s.mu.Unlock()

	reaped := make([]string, 0, len(expired))
	for _, item := range expired {
		if _, err := s.TerminateSession(item.id, item.reason, now); err == nil {
			reaped = append(reaped, item.id)
		}
	}
	return reaped
}

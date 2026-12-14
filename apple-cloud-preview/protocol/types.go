package protocol

import "time"

// PlatformType distinguishes iOS Simulator apps from macOS Desktop apps.
// They require fundamentally different isolation models:
//   - PlatformIOS: Process-level isolation via `xcrun simctl clone` (6-10 concurrent per Mac).
//   - PlatformMacOS: Full guest OS VM isolation via `tart` / Virtualization.framework
//     (strictly capped at <= 2 concurrent VMs per physical Mac per Apple macOS SLA,
//     preventing single-WindowServer cursor/focus contention).
type PlatformType string

const (
	PlatformIOS   PlatformType = "ios_simulator"
	PlatformMacOS PlatformType = "macos_vm"
)

// AppleSLAMaxMacOSVMsPerHost enforces Apple's macOS Software License Agreement
// and Virtualization.framework kernel limit of at most 2 concurrent macOS guest VMs per physical Mac.
const AppleSLAMaxMacOSVMsPerHost = 2

// BuildStatus tracks the fast zero-signing build lifecycle.
type BuildStatus string

const (
	BuildQueued            BuildStatus = "queued"
	BuildCloningCoW        BuildStatus = "cloning_cow"        // APFS `cp -c` warm DerivedData clone (<0.2s)
	BuildCompiling         BuildStatus = "compiling"          // Incremental `xcodebuild` without code signing friction
	BuildUploadingArtifact BuildStatus = "uploading_artifact" // Compressing & pushing `.app.zip` to internal store
	BuildReady             BuildStatus = "ready"              // Build slot released; ready for on-demand mobile preview
	BuildFailed            BuildStatus = "failed"
)

// BuildRequest represents an incoming request to compile or stage an iOS or macOS app.
type BuildRequest struct {
	AppName      string       `json:"app_name"`
	BundleID     string       `json:"bundle_id"`
	Platform     PlatformType `json:"platform"`
	RepoURL      string       `json:"repo_url"`
	Branch       string       `json:"branch"`
	Scheme       string       `json:"scheme"`
	TargetDevice string       `json:"target_device"` // e.g. "iPhone 16 Pro" or "macOS 15 Sequoia (1280x800 HiDPI)"
	XcodeVersion string       `json:"xcode_version"` // e.g. "16.2"
	UseWarmCache bool         `json:"use_warm_cache"`
}

// BuildStageMetric records timing for each phase of the fast build pipeline.
type BuildStageMetric struct {
	Stage      BuildStatus `json:"stage"`
	DurationMs int64       `json:"duration_ms"`
	Detail     string      `json:"detail"`
}

// BuildJob stores metadata, logs, and decoupled artifact location for a build.
type BuildJob struct {
	ID              string             `json:"id"`
	AppName         string             `json:"app_name"`
	BundleID        string             `json:"bundle_id"`
	Platform        PlatformType       `json:"platform"`
	RepoURL         string             `json:"repo_url"`
	Branch          string             `json:"branch"`
	Scheme          string             `json:"scheme"`
	TargetDevice    string             `json:"target_device"`
	XcodeVersion    string             `json:"xcode_version"`
	UseWarmCache    bool               `json:"use_warm_cache"`
	Status          BuildStatus        `json:"status"`
	AssignedWorker  string             `json:"assigned_worker,omitempty"`
	BuildSlotActive bool               `json:"build_slot_active"` // False immediately once artifact is uploaded!
	ArtifactURI     string             `json:"artifact_uri,omitempty"`
	ArtifactSizeMB  float64            `json:"artifact_size_mb,omitempty"`
	CacheHitRatio   float64            `json:"cache_hit_ratio,omitempty"`
	TotalDurationMs int64              `json:"total_duration_ms,omitempty"`
	Revision        int                `json:"revision"`
	ParentBuildID   string             `json:"parent_build_id,omitempty"`
	CommitSHA       string             `json:"commit_sha,omitempty"`
	FeedbackID      string             `json:"feedback_id,omitempty"`
	Overrides       *UIThemeOverrides  `json:"overrides,omitempty"`
	Stages          []BuildStageMetric `json:"stages"`
	Logs            []string           `json:"logs"`
	PreviewURL      string             `json:"preview_url,omitempty"`
	CreatedAt       time.Time          `json:"created_at"`
	UpdatedAt       time.Time          `json:"updated_at"`
}

// WorkerMode selects the execution engine on a build/preview worker node.
const (
	WorkerModeSimulated = "simulated" // Cross-platform in-memory interactive simulator for CI/UI testing
	WorkerModeDarwin    = "darwin"    // Native Apple Silicon macOS host (APFS CoW + xcodebuild + simctl/Tart)
	WorkerModeSimbox    = "simbox"    // Ubuntu x86_64 Linux host (simbox + x86sim/xtool zero-VM iOS + reims-vgpu KVM)
)

// WorkerNode describes a compute worker (Apple Silicon Mac or Ubuntu simbox host) registered in the pool.
type WorkerNode struct {
	ID               string    `json:"id"`
	Hostname         string    `json:"hostname"`
	Chip             string    `json:"chip"`          // e.g. "Apple M4 Pro" or "Ubuntu x86_64 + simbox (Vulkan)"
	MemoryGB         int       `json:"memory_gb"`     // e.g. 64
	XcodeVersion     string    `json:"xcode_version"` // e.g. "16.2" or "27.2 (xtool slim)"
	Mode             string    `json:"mode"`          // "darwin", "simbox", or "simulated"
	Address          string    `json:"address"`
	MaxBuildSlots    int       `json:"max_build_slots"`
	ActiveBuildSlots int       `json:"active_build_slots"`
	MaxIOSSlots      int       `json:"max_ios_slots"`
	ActiveIOSSlots   int       `json:"active_ios_slots"`
	WarmIOSPool      int       `json:"warm_ios_pool"`
	MaxMacOSSlots    int       `json:"max_macos_slots"` // Capped at <= 2 (AppleSLAMaxMacOSVMsPerHost)
	ActiveMacOSSlots int       `json:"active_macos_slots"`
	WarmMacOSPool    int       `json:"warm_macos_pool"`
	Healthy          bool      `json:"healthy"`
	LastHeartbeat    time.Time `json:"last_heartbeat"`
}

// SessionStatus represents the lifecycle of an on-demand mobile preview session.
type SessionStatus string

const (
	SessionBooting    SessionStatus = "booting"
	SessionStreaming  SessionStatus = "streaming"
	SessionTerminated SessionStatus = "terminated"
)

// PreviewSession binds an on-demand runtime sandbox (iOS Simulator or Tart macOS VM)
// to one or more mobile viewers via WebRTC/LiveKit or Direct WS Relay.
type PreviewSession struct {
	ID              string        `json:"id"`
	BuildID         string        `json:"build_id"`
	AppName         string        `json:"app_name"`
	BundleID        string        `json:"bundle_id"`
	Platform        PlatformType  `json:"platform"`
	TargetDevice    string        `json:"target_device"`
	WorkerID        string        `json:"worker_id"`
	SandboxID       string        `json:"sandbox_id"` // Simulator UDID or Tart VM instance name
	IsolationType   string        `json:"isolation_type"`
	Status          SessionStatus `json:"status"`
	LiveKitURL      string        `json:"livekit_url"`
	LiveKitRoom     string        `json:"livekit_room"`
	LiveKitToken    string        `json:"livekit_token"`
	RelayWSPath     string        `json:"relay_ws_path"`
	ViewportWidth   int           `json:"viewport_width"`
	ViewportHeight  int           `json:"viewport_height"`
	IdleTimeoutSec  int           `json:"idle_timeout_sec"`
	MaxDurationSec  int           `json:"max_duration_sec"`
	TerminateReason string        `json:"terminate_reason,omitempty"`
	CreatedAt       time.Time     `json:"created_at"`
	LastActiveAt    time.Time     `json:"last_active_at"`
	ExpiresAt       time.Time     `json:"expires_at"`
}

// HIDEventType enumerates mobile-to-cloud reverse control actions.
type HIDEventType string

const (
	// Direct touch gestures (primarily iOS Simulator or macOS Direct Touch mode)
	HIDTouchDown HIDEventType = "touch_down"
	HIDTouchMove HIDEventType = "touch_move"
	HIDTouchUp   HIDEventType = "touch_up"

	// Virtual Trackpad gestures (designed for operating macOS Desktop apps on a mobile phone)
	HIDMouseMoveRel HIDEventType = "mouse_move_rel" // Relative delta (dx, dy) supporting macOS onHover!
	HIDMouseMoveAbs HIDEventType = "mouse_move_abs" // Normalized absolute move (x, y)
	HIDMouseClick   HIDEventType = "mouse_click"    // button: "left" | "right" | "double"
	HIDMouseScroll  HIDEventType = "mouse_scroll"   // Two-finger smooth scroll wheel (dx, dy)

	// Keyboard, shortcuts & Mobile Native IME input sync
	HIDKeyCombo  HIDEventType = "key_combo"  // e.g. key="n", modifiers=["cmd"]
	HIDTextInput HIDEventType = "text_input" // Batch string injected from phone's native soft keyboard

	// System & Simulator assistive controls
	HIDSystemAction HIDEventType = "system_action" // "home" | "rotate" | "shake" | "focus_window" | "ping"
)

// HIDEvent is sent over WebRTC DataChannel or WebSocket Relay from the phone to the Mac Streamer/Worker.
type HIDEvent struct {
	Seq       int64        `json:"seq"`
	ClientTs  int64        `json:"client_ts"` // Unix milliseconds for real-time RTT calculation
	Type      HIDEventType `json:"type"`
	X         float64      `json:"x,omitempty"`         // Normalized [0.0, 1.0]
	Y         float64      `json:"y,omitempty"`         // Normalized [0.0, 1.0]
	DX        float64      `json:"dx,omitempty"`        // Normalized delta for virtual trackpad / scroll
	DY        float64      `json:"dy,omitempty"`        // Normalized delta for virtual trackpad / scroll
	Button    string       `json:"button,omitempty"`    // "left" | "right" | "double"
	Key       string       `json:"key,omitempty"`       // Key name e.g. "Escape", "Tab", "n", "w"
	Modifiers []string     `json:"modifiers,omitempty"` // ["cmd", "opt", "ctrl", "shift"]
	Text      string       `json:"text,omitempty"`      // Native IME text payload
	Action    string       `json:"action,omitempty"`    // System action identifier
}

// Rect describes normalized window bounds [0.0, 1.0] reported by macOS Accessibility (AXUIElement)
// so the mobile viewer can auto-zoom onto the active macOS application window.
type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// UIElement represents an interactive region in the streamed viewport metadata / simulated framebuffer.
type UIElement struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // "button", "tab", "card", "input", "menuitem", "switch", "traffic_light"
	Label    string `json:"label"`
	Subtitle string `json:"subtitle,omitempty"`
	Active   bool   `json:"active,omitempty"`
	Hovered  bool   `json:"hovered,omitempty"`
	Value    string `json:"value,omitempty"`
	Bounds   Rect   `json:"bounds"`
}

// FrameState carries real-time interactive visual state & encoder telemetry from Mac Worker to Mobile Viewer.
type FrameState struct {
	SessionID      string       `json:"session_id"`
	Platform       PlatformType `json:"platform"`
	Seq            int64        `json:"seq"`
	AckClientTs    int64        `json:"ack_client_ts,omitempty"`
	ServerTs       int64        `json:"server_ts"`
	Orientation    string       `json:"orientation"` // "portrait" | "landscape"
	ViewportW      int          `json:"viewport_w"`
	ViewportH      int          `json:"viewport_h"`
	AppName        string       `json:"app_name"`
	ActiveScreen   string       `json:"active_screen"` // e.g. "home_dashboard", "springboard", "debug_menu"
	CursorX        float64      `json:"cursor_x"`      // macOS virtual cursor [0.0, 1.0]
	CursorY        float64      `json:"cursor_y"`
	HoveredID      string       `json:"hovered_id,omitempty"`
	FocusedWindow  Rect         `json:"focused_window"` // Active NSWindow bounds for mobile Auto-Focus mode
	WindowAutoFit  bool         `json:"window_auto_fit"`
	ContextMenu    *ContextMenu `json:"context_menu,omitempty"`
	InputText      string       `json:"input_text"`
	ScrollOffset   float64      `json:"scroll_offset"`
	MetricValue    int          `json:"metric_value"`
	ToggleStates   map[string]bool `json:"toggle_states,omitempty"`
	OpenTabs       []string     `json:"open_tabs,omitempty"`
	ActiveTab      string       `json:"active_tab,omitempty"`
	StatusBanner   string            `json:"status_banner,omitempty"`
	Revision       int               `json:"revision"`
	CommitSHA      string            `json:"commit_sha,omitempty"`
	Theme          *UIThemeOverrides `json:"theme,omitempty"`
	Elements       []UIElement       `json:"elements"`
	EncoderCodec   string            `json:"encoder_codec"`   // e.g. "H.264 (VideoToolbox Zero-B)"
	CaptureBackend string            `json:"capture_backend"` // e.g. "ScreenCaptureKit 60fps"
}

// ContextMenu models a macOS right-click NSMenu triggered by two-finger tap on mobile.
type ContextMenu struct {
	Visible bool     `json:"visible"`
	X       float64  `json:"x"`
	Y       float64  `json:"y"`
	Items   []string `json:"items"`
}

// WSMessage wraps bidirectional messages over the session WebSocket / DataChannel relay.
type WSMessage struct {
	Type     string      `json:"type"` // "hid_event" | "frame_state" | "console_log" | "session_event" | "pong"
	Role     string      `json:"role,omitempty"`
	HID      *HIDEvent   `json:"hid,omitempty"`
	Frame    *FrameState `json:"frame,omitempty"`
	LogLine  string      `json:"log_line,omitempty"`
	Message  string      `json:"message,omitempty"`
	ClientTs int64       `json:"client_ts,omitempty"`
	ServerTs int64       `json:"server_ts,omitempty"`
}

// WorkerPollResponse returns pending build, session, teardown, or in-place hot-reload tasks.
type WorkerPollResponse struct {
	BuildTask      *BuildJob       `json:"build_task,omitempty"`
	SessionTask    *PreviewSession `json:"session_task,omitempty"`
	StopSandboxes  []string        `json:"stop_sandboxes,omitempty"`
	HotReloadTasks []HotReloadTask `json:"hot_reload_tasks,omitempty"`
}

// BuildProgressUpdate is reported by Mac Worker during fast build execution.
type BuildProgressUpdate struct {
	BuildID         string            `json:"build_id"`
	WorkerID        string            `json:"worker_id"`
	Status          BuildStatus       `json:"status"`
	LogLine         string            `json:"log_line,omitempty"`
	StageMetric     *BuildStageMetric `json:"stage_metric,omitempty"`
	ArtifactURI     string            `json:"artifact_uri,omitempty"`
	ArtifactSizeMB  float64           `json:"artifact_size_mb,omitempty"`
	CacheHitRatio   float64           `json:"cache_hit_ratio,omitempty"`
	TotalDurationMs int64             `json:"total_duration_ms,omitempty"`
}

// UIThemeOverrides captures visual & interactive code modifications produced by the cloud coder
// and hot-reloaded live onto the previewing simulator/VM without disconnecting the phone.
type UIThemeOverrides struct {
	AccentColor        string `json:"accent_color,omitempty"`         // Hex color e.g. "#10b981", "#ef4444"
	ButtonCornerRadius int    `json:"button_corner_radius,omitempty"` // Corner radius px e.g. 13, 24
	PrimaryButtonLabel string `json:"primary_button_label,omitempty"` // Custom primary CTA text
	TitleBanner        string `json:"title_banner,omitempty"`         // Updated subtitle / status banner
	DarkSurface        bool   `json:"dark_surface,omitempty"`         // Dark appearance toggle
	CustomNote         string `json:"custom_note,omitempty"`          // Injected copy / fix note
}

// FeedbackStatus tracks a closed-loop cloud feedback -> code edit -> self-healing build -> hot-reload task.
type FeedbackStatus string

const (
	FeedbackReceived    FeedbackStatus = "received"
	FeedbackCoding      FeedbackStatus = "coding"
	FeedbackVerifying   FeedbackStatus = "verifying_build"
	FeedbackHotReloaded FeedbackStatus = "hot_reloaded"
	FeedbackFailed      FeedbackStatus = "failed"
)

// CoderProvider selects which cloud coding agent executes feedback-driven code modifications.
const (
	CoderProviderAuto         = "auto"              // Auto-detects best configured provider, falling back to builtin
	CoderProviderClaudeCode   = "claude-code"       // Anthropic Claude Code CLI (`claude -p ... --output-format json`)
	CoderProviderClaudeAPI    = "claude-api"        // Native Anthropic Messages API (`POST /v1/messages`, multimodal)
	CoderProviderCodex        = "codex"             // OpenAI Codex CLI (`codex exec --full-auto`)
	CoderProviderAntigravity  = "antigravity"       // Antigravity (反重力) CLI / Bridge Webhook adapter
	CoderProviderOpenAICompat = "openai-compatible" // OpenAI / Gemini OpenAI-Compat / DeepSeek / Ollama HTTP API
	CoderProviderBuiltin      = "builtin"           // Zero-key deterministic SwiftUI patcher (always available)
)

// CoderProviderInfo describes an available coding agent provider and its host readiness.
type CoderProviderInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"` // "cli" | "http-api" | "cli-or-webhook" | "builtin"
	Configured  bool   `json:"configured"`
	Detail      string `json:"detail"`
	Recommended bool   `json:"recommended,omitempty"`
}

// FeedbackRequest is submitted directly from the mobile previewer or web studio.
type FeedbackRequest struct {
	SessionID            string   `json:"session_id,omitempty"`
	BuildID              string   `json:"build_id"`
	Comment              string   `json:"comment"`
	CoderProvider        string   `json:"coder_provider,omitempty"` // "auto" | "claude-code" | "claude-api" | "codex" | "antigravity" | "openai-compatible" | "builtin"
	Annotation           *Rect    `json:"annotation,omitempty"`
	ElementID            string   `json:"element_id,omitempty"`
	ElementLabel         string   `json:"element_label,omitempty"`
	RecentLogs           []string `json:"recent_logs,omitempty"`
	ScreenshotDataURL    string   `json:"screenshot_data_url,omitempty"`
	SimulateCompileError bool     `json:"simulate_compile_error,omitempty"` // Exercises AI self-healing retry loop
}

// FeedbackTask stores the complete cloud closed-loop audit trail: comment, hit UI element,
// generated SwiftUI Unified Diff, self-healing build attempts, new revision, and PR draft.
type FeedbackTask struct {
	ID             string            `json:"id"`
	SessionID      string            `json:"session_id,omitempty"`
	BuildID        string            `json:"build_id"`
	NewBuildID     string            `json:"new_build_id,omitempty"`
	AppName        string            `json:"app_name"`
	Platform       PlatformType      `json:"platform"`
	Branch         string            `json:"branch"`
	Revision       int               `json:"revision"`
	CommitSHA      string            `json:"commit_sha,omitempty"`
	Status         FeedbackStatus    `json:"status"`
	Attempts       int               `json:"attempts"`
	CoderBackend   string            `json:"coder_backend"` // e.g. "claude-code", "codex", "antigravity", "claude-api", "openai-compatible", "builtin-swiftui-coder"
	Comment        string            `json:"comment"`
	Annotation     *Rect             `json:"annotation,omitempty"`
	ElementID      string            `json:"element_id,omitempty"`
	ElementLabel   string            `json:"element_label,omitempty"`
	RecentLogs     []string          `json:"recent_logs,omitempty"`
	Summary        string            `json:"summary,omitempty"`
	UnifiedDiff    string            `json:"unified_diff,omitempty"`
	SwiftSource    string            `json:"swift_source,omitempty"`
	Overrides      *UIThemeOverrides `json:"overrides,omitempty"`
	Logs           []string          `json:"logs"`
	PRDraft        *PRDraft          `json:"pr_draft,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// HotReloadTask instructs a worker to install & relaunch a newly built revision IN PLACE
// on an active simulator/VM without tearing down the session or disconnecting mobile viewers.
type HotReloadTask struct {
	SessionID  string            `json:"session_id"`
	SandboxID  string            `json:"sandbox_id"`
	NewBuildID string            `json:"new_build_id"`
	Revision   int               `json:"revision"`
	CommitSHA  string            `json:"commit_sha"`
	Summary    string            `json:"summary"`
	Overrides  *UIThemeOverrides `json:"overrides,omitempty"`
}

// RevisionEntry records an immutable previewable revision in an iteration timeline for instant rollback.
type RevisionEntry struct {
	Revision    int               `json:"revision"`
	BuildID     string            `json:"build_id"`
	CommitSHA   string            `json:"commit_sha"`
	Summary     string            `json:"summary"`
	FeedbackID  string            `json:"feedback_id,omitempty"`
	Overrides   *UIThemeOverrides `json:"overrides,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
}

// PRDraft holds a ready-to-open GitHub Pull Request specification produced upon mobile sign-off.
type PRDraft struct {
	Title      string    `json:"title"`
	HeadBranch string    `json:"head_branch"`
	BaseBranch string    `json:"base_branch"`
	Body       string    `json:"body"`
	PreviewURL string    `json:"preview_url"`
	CommitSHA  string    `json:"commit_sha"`
	CreatedAt  time.Time `json:"created_at"`
}


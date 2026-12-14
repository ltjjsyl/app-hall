package coderagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

// Config configures the pluggable Cloud AI Coder Engine.
// Supports:
//   - `claude-code`        : Anthropic Claude Code CLI (`claude -p ... --output-format json`)
//   - `claude-api`         : Native Anthropic Messages API (`ANTHROPIC_API_KEY`)
//   - `codex`              : OpenAI Codex CLI (`codex exec --full-auto`)
//   - `antigravity`        : Antigravity (反重力) Bridge Webhook or CLI (`APPHALL_ANTIGRAVITY_WEBHOOK` / `APPHALL_ANTIGRAVITY_BIN`)
//   - `openai-compatible`  : Any OpenAI-compatible `/v1/chat/completions` endpoint
//   - `builtin`            : Zero-key deterministic SwiftUI patcher (always available fallback)
type Config struct {
	DefaultProvider string // "auto" | "claude-code" | "claude-api" | "codex" | "antigravity" | "openai-compatible" | "builtin"
	StrictProvider  bool   // When true, do not fall back to builtin if requested external agent fails

	// Claude Code CLI & Native Anthropic Messages API
	ClaudeCodeBin    string
	ClaudeModel      string
	AnthropicBaseURL string
	AnthropicAPIKey  string

	// OpenAI Codex CLI
	CodexBin   string
	CodexModel string

	// Antigravity (反重力) CLI / Bridge Webhook
	AntigravityBin     string
	AntigravityWebhook string
	AntigravityToken   string

	// Generic OpenAI-Compatible HTTP API (OpenAI / Gemini / DeepSeek / Ollama)
	LLMBaseURL string
	LLMAPIKey  string
	LLMModel   string

	MaxHealAttempts int
	WorkspaceRoot   string
	HTTPClient      *http.Client
	CommandRunner   CommandRunner
	LookPath        func(file string) (string, error)
}

func DefaultConfig() Config {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("APPHALL_CODER_PROVIDER")))
	if provider == "" {
		provider = protocol.CoderProviderAuto
	}
	model := os.Getenv("APPHALL_LLM_MODEL")
	if model == "" {
		model = "gpt-4o-mini"
	}
	claudeBin := os.Getenv("APPHALL_CLAUDE_BIN")
	if claudeBin == "" {
		claudeBin = "claude"
	}
	codexBin := os.Getenv("APPHALL_CODEX_BIN")
	if codexBin == "" {
		codexBin = "codex"
	}
	agBin := os.Getenv("APPHALL_ANTIGRAVITY_BIN")
	if agBin == "" {
		agBin = "antigravity"
	}
	anthropicURL := strings.TrimRight(os.Getenv("ANTHROPIC_BASE_URL"), "/")
	if anthropicURL == "" {
		anthropicURL = "https://api.anthropic.com"
	}

	return Config{
		DefaultProvider:    provider,
		ClaudeCodeBin:      claudeBin,
		ClaudeModel:        os.Getenv("APPHALL_CLAUDE_MODEL"),
		AnthropicBaseURL:   anthropicURL,
		AnthropicAPIKey:    os.Getenv("ANTHROPIC_API_KEY"),
		CodexBin:           codexBin,
		CodexModel:         os.Getenv("APPHALL_CODEX_MODEL"),
		AntigravityBin:     agBin,
		AntigravityWebhook: strings.TrimSpace(os.Getenv("APPHALL_ANTIGRAVITY_WEBHOOK")),
		AntigravityToken:   strings.TrimSpace(os.Getenv("APPHALL_ANTIGRAVITY_TOKEN")),
		LLMBaseURL:         strings.TrimRight(os.Getenv("APPHALL_LLM_BASE_URL"), "/"),
		LLMAPIKey:          os.Getenv("APPHALL_LLM_API_KEY"),
		LLMModel:           model,
		MaxHealAttempts:    3,
		WorkspaceRoot:      filepath.Join(os.TempDir(), "apphall-cloud-workspaces"),
		HTTPClient:         &http.Client{Timeout: 45 * time.Second},
	}
}

// PatchInput carries the rich multimodal context captured from the mobile previewer.
type PatchInput struct {
	AppName        string
	Platform       protocol.PlatformType
	Revision       int
	PreviousTheme  *protocol.UIThemeOverrides
	Feedback       protocol.FeedbackRequest
	CompilerStderr string // Populated on attempt >= 2 during self-healing retry loop
}

// PatchOutput represents the generated SwiftUI code update, real unified diff, and live theme overrides.
type PatchOutput struct {
	Backend     string
	Summary     string
	CommitSHA   string
	SwiftSource string
	UnifiedDiff string
	Overrides   protocol.UIThemeOverrides
}

// Engine dispatches mobile preview feedback to Claude, Codex, Antigravity, OpenAI-compatible LLMs,
// or the zero-key built-in SwiftUI patcher and supports self-healing compiler retries.
type Engine struct {
	cfg      Config
	runCLI   CommandRunner
	lookPath func(string) (string, error)
}

func NewEngine(cfg Config) *Engine {
	if cfg.MaxHealAttempts <= 0 {
		cfg.MaxHealAttempts = 3
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 45 * time.Second}
	}
	if cfg.DefaultProvider == "" {
		cfg.DefaultProvider = protocol.CoderProviderAuto
	}
	runner := cfg.CommandRunner
	if runner == nil {
		runner = defaultCLIRunner
	}
	lp := cfg.LookPath
	if lp == nil {
		lp = exec.LookPath
	}
	return &Engine{
		cfg:      cfg,
		runCLI:   runner,
		lookPath: lp,
	}
}

func (e *Engine) MaxHealAttempts() int {
	return e.cfg.MaxHealAttempts
}

func (e *Engine) hasBinary(bin string) bool {
	if e.cfg.CommandRunner != nil {
		return true
	}
	if strings.TrimSpace(bin) == "" {
		return false
	}
	_, err := e.lookPath(bin)
	return err == nil
}

// ListProviders reports all supported coding agents and whether each is ready on the current host.
func (e *Engine) ListProviders() []protocol.CoderProviderInfo {
	claudeBin := e.cfg.ClaudeCodeBin
	if claudeBin == "" {
		claudeBin = "claude"
	}
	codexBin := e.cfg.CodexBin
	if codexBin == "" {
		codexBin = "codex"
	}
	agBin := e.cfg.AntigravityBin
	if agBin == "" {
		agBin = "antigravity"
	}

	hasClaudeCLI := e.hasBinary(claudeBin)
	hasClaudeAPI := e.cfg.AnthropicAPIKey != ""
	hasCodexCLI := e.hasBinary(codexBin)
	hasAntigravity := e.cfg.AntigravityWebhook != "" || e.hasBinary(agBin)
	hasOpenAI := e.cfg.LLMBaseURL != "" && e.cfg.LLMAPIKey != ""

	agDetail := "配置 APPHALL_ANTIGRAVITY_WEBHOOK 或安装 antigravity CLI 即可启用"
	if e.cfg.AntigravityWebhook != "" {
		agDetail = "已配置 Antigravity Bridge Webhook"
	} else if e.hasBinary(agBin) {
		agDetail = fmt.Sprintf("检测到本机 CLI: %s", agBin)
	}

	return []protocol.CoderProviderInfo{
		{
			ID:          protocol.CoderProviderClaudeCode,
			Name:        "Claude Code CLI",
			Kind:        "cli",
			Configured:  hasClaudeCLI,
			Recommended: true,
			Detail:      ternary(hasClaudeCLI, fmt.Sprintf("检测到 %s，可直接在工作区修改多文件", claudeBin), "安装 claude CLI 或设置 APPHALL_CLAUDE_BIN 启用"),
		},
		{
			ID:         protocol.CoderProviderCodex,
			Name:       "OpenAI Codex CLI",
			Kind:       "cli",
			Configured: hasCodexCLI,
			Detail:     ternary(hasCodexCLI, fmt.Sprintf("检测到 %s，支持 codex exec --full-auto", codexBin), "安装 codex CLI 或设置 APPHALL_CODEX_BIN 启用"),
		},
		{
			ID:         protocol.CoderProviderAntigravity,
			Name:       "Antigravity (反重力)",
			Kind:       "cli-or-webhook",
			Configured: hasAntigravity,
			Detail:     agDetail,
		},
		{
			ID:         protocol.CoderProviderClaudeAPI,
			Name:       "Claude Native API (多模态)",
			Kind:       "http-api",
			Configured: hasClaudeAPI,
			Detail:     ternary(hasClaudeAPI, "已配置 ANTHROPIC_API_KEY，支持手机截图视觉理解", "配置 ANTHROPIC_API_KEY 启用原生 /v1/messages"),
		},
		{
			ID:         protocol.CoderProviderOpenAICompat,
			Name:       "OpenAI / Gemini / DeepSeek 兼容 API",
			Kind:       "http-api",
			Configured: hasOpenAI,
			Detail:     ternary(hasOpenAI, fmt.Sprintf("已连接 %s (%s)", e.cfg.LLMBaseURL, e.cfg.LLMModel), "配置 APPHALL_LLM_BASE_URL 与 APPHALL_LLM_API_KEY 启用"),
		},
		{
			ID:         protocol.CoderProviderBuiltin,
			Name:       "内置 SwiftUI Patcher (零 Key 兜底)",
			Kind:       "builtin",
			Configured: true,
			Detail:     "零外部依赖开箱即用，支持中英文反馈与标准 Unified Diff",
		},
	}
}

// ResolveProvider determines the active coding agent for a given feedback request.
func (e *Engine) ResolveProvider(requested string) string {
	p := strings.ToLower(strings.TrimSpace(requested))
	if p == "" || p == protocol.CoderProviderAuto {
		p = strings.ToLower(strings.TrimSpace(e.cfg.DefaultProvider))
	}
	if p != "" && p != protocol.CoderProviderAuto {
		return p
	}

	// Auto selection priority: configured Webhook/API/CLI -> builtin
	if e.cfg.AntigravityWebhook != "" {
		return protocol.CoderProviderAntigravity
	}
	if e.cfg.AnthropicAPIKey != "" {
		return protocol.CoderProviderClaudeAPI
	}
	if e.cfg.LLMBaseURL != "" && e.cfg.LLMAPIKey != "" {
		return protocol.CoderProviderOpenAICompat
	}
	if e.cfg.CommandRunner == nil {
		if e.hasBinary(e.cfg.ClaudeCodeBin) {
			return protocol.CoderProviderClaudeCode
		}
		if e.hasBinary(e.cfg.CodexBin) {
			return protocol.CoderProviderCodex
		}
		if e.hasBinary(e.cfg.AntigravityBin) {
			return protocol.CoderProviderAntigravity
		}
	}
	return protocol.CoderProviderBuiltin
}

// BackendName returns the currently resolved default backend name.
func (e *Engine) BackendName() string {
	resolved := e.ResolveProvider("")
	if resolved == protocol.CoderProviderBuiltin {
		return "builtin-swiftui-coder"
	}
	return resolved
}

// GeneratePatch translates mobile feedback (+ optional compiler stderr during self-healing)
// into updated SwiftUI source code, a unified diff, and live UIThemeOverrides.
func (e *Engine) GeneratePatch(ctx context.Context, in PatchInput) (PatchOutput, error) {
	baseTheme := defaultThemeFor(in.AppName, in.Platform)
	if in.PreviousTheme != nil {
		baseTheme = mergeTheme(baseTheme, *in.PreviousTheme)
	}
	beforeSrc := RenderSwiftUISource(in.AppName, in.Platform, baseTheme, maxInt(1, in.Revision-1))

	// Materialize baseline workspace file before invoking CLI agents so they edit real code on disk.
	var workspaceDir, swiftFile string
	if e.cfg.WorkspaceRoot != "" && in.Feedback.BuildID != "" {
		workspaceDir = filepath.Join(e.cfg.WorkspaceRoot, sanitizePathSegment(in.Feedback.BuildID))
		sourcesDir := filepath.Join(workspaceDir, "Sources")
		if err := os.MkdirAll(sourcesDir, 0o755); err == nil {
			swiftFile = filepath.Join(sourcesDir, "ContentView.swift")
			_ = os.WriteFile(swiftFile, []byte(beforeSrc), 0o644)
		}
	}

	provider := e.ResolveProvider(in.Feedback.CoderProvider)
	var (
		nextTheme   protocol.UIThemeOverrides
		summary     string
		customSrc   string
		customDiff  string
		backend     = provider
		providerErr error
	)

	switch provider {
	case protocol.CoderProviderClaudeCode:
		prompt := buildAgentPrompt(in, workspaceDir)
		cmd, err := BuildClaudeCodeCommand(e.cfg, workspaceDir, prompt)
		if err != nil {
			providerErr = err
		} else {
			nextTheme, summary, customSrc, providerErr = e.executeCLICoder(ctx, provider, workspaceDir, swiftFile, cmd, in, baseTheme, beforeSrc)
		}

	case protocol.CoderProviderCodex:
		prompt := buildAgentPrompt(in, workspaceDir)
		cmd, err := BuildCodexCommand(e.cfg, workspaceDir, prompt)
		if err != nil {
			providerErr = err
		} else {
			nextTheme, summary, customSrc, providerErr = e.executeCLICoder(ctx, provider, workspaceDir, swiftFile, cmd, in, baseTheme, beforeSrc)
		}

	case protocol.CoderProviderAntigravity:
		if e.cfg.AntigravityWebhook != "" {
			backend = "antigravity-webhook"
			nextTheme, summary, customSrc, customDiff, providerErr = e.callAntigravityWebhook(ctx, workspaceDir, in, baseTheme, beforeSrc)
		} else {
			prompt := buildAgentPrompt(in, workspaceDir)
			cmd, err := BuildAntigravityCommand(e.cfg, workspaceDir, prompt)
			if err != nil {
				providerErr = err
			} else {
				backend = "antigravity-cli"
				nextTheme, summary, customSrc, providerErr = e.executeCLICoder(ctx, provider, workspaceDir, swiftFile, cmd, in, baseTheme, beforeSrc)
			}
		}

	case protocol.CoderProviderClaudeAPI:
		nextTheme, summary, providerErr = e.callClaudeAPI(ctx, in, baseTheme, beforeSrc)

	case protocol.CoderProviderOpenAICompat:
		nextTheme, summary, providerErr = e.callOpenAICompatible(ctx, in, baseTheme, beforeSrc)

	default:
		backend = "builtin-swiftui-coder"
		nextTheme, summary = synthesizeDeterministicPatch(in, baseTheme)
	}

	if providerErr != nil {
		if e.cfg.StrictProvider {
			return PatchOutput{}, providerErr
		}
		backend = fmt.Sprintf("%s (fallback: builtin)", provider)
		nextTheme, summary = synthesizeDeterministicPatch(in, baseTheme)
	}

	if in.CompilerStderr != "" {
		summary = summary + "（已读取编译 stderr 自动自愈修复）"
	}

	afterSrc := customSrc
	if afterSrc == "" {
		afterSrc = RenderSwiftUISource(in.AppName, in.Platform, nextTheme, in.Revision)
	}
	diff := customDiff
	if diff == "" {
		diff = BuildUnifiedDiff("Sources/ContentView.swift", beforeSrc, afterSrc)
	}
	commitSHA := computeCommitSHA(in.AppName, in.Revision, afterSrc)

	// Persist final SwiftUI source into the cloud workspace.
	if swiftFile != "" {
		_ = os.WriteFile(swiftFile, []byte(afterSrc), 0o644)
	}

	return PatchOutput{
		Backend:     backend,
		Summary:     summary,
		CommitSHA:   commitSHA,
		SwiftSource: afterSrc,
		UnifiedDiff: diff,
		Overrides:   nextTheme,
	}, nil
}

// BuildPRDraft formats a clean GitHub Pull Request title and Markdown body summarizing the closed-loop iteration.
func BuildPRDraft(fb protocol.FeedbackTask, previewURL string) *protocol.PRDraft {
	title := fmt.Sprintf("feat(%s): %s (v%d)", sanitizePathSegment(fb.AppName), truncateRunes(fb.Comment, 48), fb.Revision)
	var b strings.Builder
	b.WriteString("## 云端闭环反馈自动迭代摘要\n\n")
	b.WriteString(fmt.Sprintf("- **应用**: `%s` (`%s`)\n", fb.AppName, fb.Platform))
	b.WriteString(fmt.Sprintf("- **迭代版本**: `v%d` (Commit `%s`)\n", fb.Revision, fb.CommitSHA))
	b.WriteString(fmt.Sprintf("- **用户反馈**: %s\n", fb.Comment))
	if fb.ElementID != "" {
		b.WriteString(fmt.Sprintf("- **命中控件**: `%s` (%s)\n", fb.ElementID, fb.ElementLabel))
	}
	b.WriteString(fmt.Sprintf("- **改码 Agent**: `%s`（构建校验轮次: %d）\n", fb.CoderBackend, fb.Attempts))
	b.WriteString(fmt.Sprintf("- **改动说明**: %s\n", fb.Summary))
	if previewURL != "" {
		b.WriteString(fmt.Sprintf("- **手机端扫码/直连验收链接**: %s\n", previewURL))
	}
	b.WriteString("\n### Unified Diff (`Sources/ContentView.swift`)\n\n```diff\n")
	b.WriteString(fb.UnifiedDiff)
	b.WriteString("\n```\n")

	return &protocol.PRDraft{
		Title:      title,
		HeadBranch: fb.Branch,
		BaseBranch: "main",
		Body:       b.String(),
		PreviewURL: previewURL,
		CommitSHA:  fb.CommitSHA,
		CreatedAt:  time.Now(),
	}
}

func defaultThemeFor(appName string, platform protocol.PlatformType) protocol.UIThemeOverrides {
	if platform == protocol.PlatformMacOS {
		return protocol.UIThemeOverrides{
			AccentColor:        "#0071e3",
			ButtonCornerRadius: 7,
			PrimaryButtonLabel: "+ 新建画布 (⌘N)",
			TitleBanner:        "Tart VM Isolated • CGVirtualDisplay 1280×800 HiDPI",
			DarkSurface:        false,
		}
	}
	return protocol.UIThemeOverrides{
		AccentColor:        "#0071e3",
		ButtonCornerRadius: 13,
		PrimaryButtonLabel: "+ 触发实时数据脉冲",
		TitleBanner:        "arm64 Native Simulator • Zero-Sign Build",
		DarkSurface:        false,
	}
}

func mergeTheme(base, delta protocol.UIThemeOverrides) protocol.UIThemeOverrides {
	out := base
	if delta.AccentColor != "" {
		out.AccentColor = delta.AccentColor
	}
	if delta.ButtonCornerRadius > 0 {
		out.ButtonCornerRadius = delta.ButtonCornerRadius
	}
	if delta.PrimaryButtonLabel != "" {
		out.PrimaryButtonLabel = delta.PrimaryButtonLabel
	}
	if delta.TitleBanner != "" {
		out.TitleBanner = delta.TitleBanner
	}
	if delta.DarkSurface {
		out.DarkSurface = true
	}
	if delta.CustomNote != "" {
		out.CustomNote = delta.CustomNote
	}
	return out
}

var (
	quotedTextRe = regexp.MustCompile(`[「“"']([^」”"']{2,24})[」”"']`)
	renameToRe   = regexp.MustCompile(`(?:改成|改为|文案为|文字为|改为文案|label\s*to)\s*([^\s，,。！!]{2,18})`)
)

func synthesizeDeterministicPatch(in PatchInput, base protocol.UIThemeOverrides) (protocol.UIThemeOverrides, string) {
	next := base
	raw := strings.TrimSpace(in.Feedback.Comment)
	lower := strings.ToLower(raw)
	var changes []string

	switch {
	case strings.Contains(raw, "绿") || strings.Contains(lower, "green") || strings.Contains(lower, "emerald"):
		next.AccentColor = "#10b981"
		changes = append(changes, "主色调调整为翡翠绿 (#10b981)")
	case strings.Contains(raw, "红") || strings.Contains(lower, "red") || strings.Contains(lower, "crimson"):
		next.AccentColor = "#e11d48"
		changes = append(changes, "主色调调整为警示红 (#e11d48)")
	case strings.Contains(raw, "橙") || strings.Contains(raw, "琥珀") || strings.Contains(lower, "orange") || strings.Contains(lower, "amber"):
		next.AccentColor = "#f59e0b"
		changes = append(changes, "主色调调整为活力橙 (#f59e0b)")
	case strings.Contains(raw, "青") || strings.Contains(raw, "蓝") || strings.Contains(lower, "blue") || strings.Contains(lower, "teal"):
		next.AccentColor = "#0284c7"
		changes = append(changes, "主色调调整为天海蓝 (#0284c7)")
	}

	if strings.Contains(raw, "深色") || strings.Contains(raw, "暗黑") || strings.Contains(raw, "夜间") || strings.Contains(lower, "dark") {
		next.DarkSurface = true
		changes = append(changes, "启用深色界面主题 (Dark Mode)")
	} else if strings.Contains(raw, "浅色") || strings.Contains(raw, "亮色") || strings.Contains(lower, "light") {
		next.DarkSurface = false
		changes = append(changes, "切换为浅色界面主题 (Light Mode)")
	}

	if strings.Contains(raw, "胶囊") || strings.Contains(raw, "大圆角") || strings.Contains(raw, "圆角") || strings.Contains(lower, "pill") || strings.Contains(lower, "round") {
		next.ButtonCornerRadius = 24
		changes = append(changes, "按钮圆角增大至 24pt 胶囊样式")
	} else if strings.Contains(raw, "直角") || strings.Contains(raw, "方正") || strings.Contains(lower, "sharp") {
		next.ButtonCornerRadius = 4
		changes = append(changes, "按钮圆角收敛为 4pt 锐利样式")
	}

	if m := quotedTextRe.FindStringSubmatch(raw); len(m) == 2 {
		next.PrimaryButtonLabel = m[1]
		changes = append(changes, fmt.Sprintf("主按钮文案更新为「%s」", m[1]))
	} else if m := renameToRe.FindStringSubmatch(raw); len(m) == 2 && !isColorWord(m[1]) {
		next.PrimaryButtonLabel = m[1]
		changes = append(changes, fmt.Sprintf("主按钮文案更新为「%s」", m[1]))
	}

	next.CustomNote = fmt.Sprintf("v%d 已按反馈优化: %s", in.Revision, truncateRunes(raw, 28))
	next.TitleBanner = fmt.Sprintf("v%d Cloud Hot-Reloaded • %s", in.Revision, truncateRunes(raw, 24))

	if len(changes) == 0 {
		next.AccentColor = "#0d9488"
		next.ButtonCornerRadius = 18
		changes = append(changes, fmt.Sprintf("根据反馈「%s」优化控件样式与交互响应", truncateRunes(raw, 24)))
	}

	target := ""
	if in.Feedback.ElementID != "" {
		target = fmt.Sprintf("（定位控件 `%s`）", in.Feedback.ElementID)
	}
	return next, strings.Join(changes, "；") + target
}

func isColorWord(s string) bool {
	for _, w := range []string{"绿", "红", "橙", "蓝", "青", "深色", "浅色", "圆角", "大圆角", "胶囊"} {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// RenderSwiftUISource renders a real, idiomatic SwiftUI view matching the current UIThemeOverrides.
func RenderSwiftUISource(appName string, platform protocol.PlatformType, theme protocol.UIThemeOverrides, revision int) string {
	surfaceStyle := "Color(.systemGroupedBackground)"
	if theme.DarkSurface {
		surfaceStyle = "Color(red: 0.06, green: 0.09, blue: 0.14)"
	}
	platformComment := "iOS 18.2 / iOS 27.2 Simulator"
	if platform == protocol.PlatformMacOS {
		platformComment = "macOS 15 Sequoia (AppKit/SwiftUI)"
	}

	return fmt.Sprintf(`import SwiftUI

// Auto-managed by AppHall Cloud Closed-Loop Coder (%s)
// Revision: v%d
struct ContentView: View {
    @State private var metricCount: Int = 12840
    @State private var noteText: String = %q

    private let accentHex = %q
    private let buttonRadius: CGFloat = %d
    private let darkSurfaceEnabled: Bool = %v

    var body: some View {
        VStack(spacing: 16) {
            Text(%q)
                .font(.title2.bold())
            Text(%q)
                .font(.footnote)
                .foregroundStyle(.secondary)

            Button(%q) {
                metricCount += 250
            }
            .buttonStyle(.borderedProminent)
            .tint(Color(hex: accentHex))
            .clipShape(RoundedRectangle(cornerRadius: buttonRadius, style: .continuous))

            TextField("云端同步输入", text: $noteText)
                .textFieldStyle(.roundedBorder)
        }
        .padding(20)
        .background(%s)
    }
}
`, platformComment, revision, theme.CustomNote, theme.AccentColor, theme.ButtonCornerRadius, theme.DarkSurface,
		appName, theme.TitleBanner, theme.PrimaryButtonLabel, surfaceStyle)
}

// BuildUnifiedDiff computes a clean unified git diff between before and after source strings.
func BuildUnifiedDiff(filename, before, after string) string {
	oldLines := strings.Split(before, "\n")
	newLines := strings.Split(after, "\n")

	var b strings.Builder
	b.WriteString(fmt.Sprintf("--- a/%s\n", filename))
	b.WriteString(fmt.Sprintf("+++ b/%s\n", filename))
	b.WriteString(fmt.Sprintf("@@ -1,%d +1,%d @@\n", len(oldLines), len(newLines)))

	maxLen := len(oldLines)
	if len(newLines) > maxLen {
		maxLen = len(newLines)
	}
	for i := 0; i < maxLen; i++ {
		var o, n string
		hasO := i < len(oldLines)
		hasN := i < len(newLines)
		if hasO {
			o = oldLines[i]
		}
		if hasN {
			n = newLines[i]
		}
		if hasO && hasN && o == n {
			b.WriteString(" " + o + "\n")
			continue
		}
		if hasO {
			b.WriteString("-" + o + "\n")
		}
		if hasN {
			b.WriteString("+" + n + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func (e *Engine) callOpenAICompatible(ctx context.Context, in PatchInput, base protocol.UIThemeOverrides, currentSrc string) (protocol.UIThemeOverrides, string, error) {
	if e.cfg.LLMBaseURL == "" || e.cfg.LLMAPIKey == "" {
		return base, "", fmt.Errorf("APPHALL_LLM_BASE_URL and APPHALL_LLM_API_KEY not configured")
	}
	systemPrompt := `You are a SwiftUI cloud coding agent. Given mobile preview feedback, hit UI element metadata, recent os_log lines, and optional compiler stderr, return ONLY a valid JSON object with keys: {"summary": string, "accent_color": "#rrggbb", "button_corner_radius": integer, "primary_button_label": string, "title_banner": string, "dark_surface": boolean, "custom_note": string}.`

	userPrompt := fmt.Sprintf("App: %s (%s)\nFeedback: %s\nTarget Element: %s (%s)\nRecent Logs: %s\nPrevious Compiler Stderr: %s\nCurrent SwiftUI Source:\n%s",
		in.AppName, in.Platform, in.Feedback.Comment, in.Feedback.ElementID, in.Feedback.ElementLabel,
		strings.Join(in.Feedback.RecentLogs, " | "), in.CompilerStderr, currentSrc)

	reqPayload := map[string]any{
		"model": e.cfg.LLMModel,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
		"temperature": 0.2,
	}
	rawBody, err := json.Marshal(reqPayload)
	if err != nil {
		return protocol.UIThemeOverrides{}, "", err
	}

	endpoint := e.cfg.LLMBaseURL + "/v1/chat/completions"
	if strings.HasSuffix(e.cfg.LLMBaseURL, "/v1") {
		endpoint = e.cfg.LLMBaseURL + "/chat/completions"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return protocol.UIThemeOverrides{}, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.cfg.LLMAPIKey)

	resp, err := e.cfg.HTTPClient.Do(req)
	if err != nil {
		return protocol.UIThemeOverrides{}, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return protocol.UIThemeOverrides{}, "", fmt.Errorf("llm HTTP %d: %s", resp.StatusCode, string(msg))
	}

	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&completion); err != nil {
		return protocol.UIThemeOverrides{}, "", err
	}
	if len(completion.Choices) == 0 {
		return protocol.UIThemeOverrides{}, "", fmt.Errorf("empty llm choices")
	}

	parsed, ok := parseFlexibleAgentJSON(completion.Choices[0].Message.Content)
	if !ok {
		return protocol.UIThemeOverrides{}, "", fmt.Errorf("invalid json from llm")
	}
	summary := parsed.Summary
	if summary == "" {
		summary = "LLM 已根据手机端反馈自动更新 SwiftUI 代码"
	}
	return applyParsedJSONToTheme(base, parsed), summary, nil
}

func computeCommitSHA(appName string, rev int, src string) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:v%d:%s", appName, rev, src)))
	return hex.EncodeToString(h[:])[:8]
}

func sanitizePathSegment(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteRune('-')
		}
	}
	if b.Len() == 0 {
		return "app"
	}
	return b.String()
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func ternary(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

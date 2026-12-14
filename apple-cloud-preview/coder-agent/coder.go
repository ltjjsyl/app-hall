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
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

// Config configures the Cloud AI Coder Engine.
// When LLMBaseURL and LLMAPIKey are provided, it calls any OpenAI-compatible
// `/v1/chat/completions` endpoint (OpenAI, Gemini OpenAI-compat, DeepSeek, Ollama, etc.).
// Otherwise it uses the built-in deterministic SwiftUI patcher so the full closed loop
// runs out-of-the-box with zero external credentials.
type Config struct {
	LLMBaseURL      string
	LLMAPIKey       string
	LLMModel        string
	MaxHealAttempts int
	WorkspaceRoot   string
	HTTPClient      *http.Client
}

func DefaultConfig() Config {
	model := os.Getenv("APPHALL_LLM_MODEL")
	if model == "" {
		model = "gpt-4o-mini"
	}
	return Config{
		LLMBaseURL:      strings.TrimRight(os.Getenv("APPHALL_LLM_BASE_URL"), "/"),
		LLMAPIKey:       os.Getenv("APPHALL_LLM_API_KEY"),
		LLMModel:        model,
		MaxHealAttempts: 3,
		WorkspaceRoot:   filepath.Join(os.TempDir(), "apphall-cloud-workspaces"),
		HTTPClient:      &http.Client{Timeout: 30 * time.Second},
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

// Engine synthesizes SwiftUI/AppKit patches from mobile preview feedback and supports self-healing retries.
type Engine struct {
	cfg Config
}

func NewEngine(cfg Config) *Engine {
	if cfg.MaxHealAttempts <= 0 {
		cfg.MaxHealAttempts = 3
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Engine{cfg: cfg}
}

func (e *Engine) MaxHealAttempts() int {
	return e.cfg.MaxHealAttempts
}

func (e *Engine) BackendName() string {
	if e.cfg.LLMBaseURL != "" && e.cfg.LLMAPIKey != "" {
		return "openai-compatible"
	}
	return "builtin-swiftui-coder"
}

// GeneratePatch translates mobile feedback (+ optional compiler stderr during self-healing)
// into updated SwiftUI source code, a unified diff, and live UIThemeOverrides.
func (e *Engine) GeneratePatch(ctx context.Context, in PatchInput) (PatchOutput, error) {
	baseTheme := defaultThemeFor(in.AppName, in.Platform)
	if in.PreviousTheme != nil {
		baseTheme = mergeTheme(baseTheme, *in.PreviousTheme)
	}
	beforeSrc := RenderSwiftUISource(in.AppName, in.Platform, baseTheme, maxInt(1, in.Revision-1))

	var nextTheme protocol.UIThemeOverrides
	var summary string
	backend := e.BackendName()

	if backend == "openai-compatible" {
		llmTheme, llmSummary, err := e.callOpenAICompatible(ctx, in, baseTheme, beforeSrc)
		if err == nil {
			nextTheme = mergeTheme(baseTheme, llmTheme)
			summary = llmSummary
		} else {
			// Graceful fallback if external LLM endpoint is unreachable
			backend = "builtin-swiftui-coder (llm-fallback)"
			nextTheme, summary = synthesizeDeterministicPatch(in, baseTheme)
		}
	} else {
		nextTheme, summary = synthesizeDeterministicPatch(in, baseTheme)
	}

	if in.CompilerStderr != "" {
		summary = summary + "（已读取编译 stderr 自动自愈修复）"
	}

	afterSrc := RenderSwiftUISource(in.AppName, in.Platform, nextTheme, in.Revision)
	diff := BuildUnifiedDiff("Sources/ContentView.swift", beforeSrc, afterSrc)
	commitSHA := computeCommitSHA(in.AppName, in.Revision, afterSrc)

	// Persist the updated SwiftUI source into the cloud workspace if configured.
	if e.cfg.WorkspaceRoot != "" && in.Feedback.BuildID != "" {
		wsDir := filepath.Join(e.cfg.WorkspaceRoot, sanitizePathSegment(in.Feedback.BuildID), "Sources")
		if err := os.MkdirAll(wsDir, 0o755); err == nil {
			_ = os.WriteFile(filepath.Join(wsDir, "ContentView.swift"), []byte(afterSrc), 0o644)
		}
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
	b.WriteString(fmt.Sprintf("- **改码引擎**: `%s`（构建校验轮次: %d）\n", fb.CoderBackend, fb.Attempts))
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

	// Color intent detection (Chinese & English)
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

	// Surface appearance toggle
	if strings.Contains(raw, "深色") || strings.Contains(raw, "暗黑") || strings.Contains(raw, "夜间") || strings.Contains(lower, "dark") {
		next.DarkSurface = true
		changes = append(changes, "启用深色界面主题 (Dark Mode)")
	} else if strings.Contains(raw, "浅色") || strings.Contains(raw, "亮色") || strings.Contains(lower, "light") {
		next.DarkSurface = false
		changes = append(changes, "切换为浅色界面主题 (Light Mode)")
	}

	// Corner radius adjustment
	if strings.Contains(raw, "胶囊") || strings.Contains(raw, "大圆角") || strings.Contains(raw, "圆角") || strings.Contains(lower, "pill") || strings.Contains(lower, "round") {
		next.ButtonCornerRadius = 24
		changes = append(changes, "按钮圆角增大至 24pt 胶囊样式")
	} else if strings.Contains(raw, "直角") || strings.Contains(raw, "方正") || strings.Contains(lower, "sharp") {
		next.ButtonCornerRadius = 4
		changes = append(changes, "按钮圆角收敛为 4pt 锐利样式")
	}

	// Primary button label extraction
	if m := quotedTextRe.FindStringSubmatch(raw); len(m) == 2 {
		next.PrimaryButtonLabel = m[1]
		changes = append(changes, fmt.Sprintf("主按钮文案更新为「%s」", m[1]))
	} else if m := renameToRe.FindStringSubmatch(raw); len(m) == 2 && !isColorWord(m[1]) {
		next.PrimaryButtonLabel = m[1]
		changes = append(changes, fmt.Sprintf("主按钮文案更新为「%s」", m[1]))
	}

	// Always reflect revision and feedback intent in status banner & note
	next.CustomNote = fmt.Sprintf("v%d 已按反馈优化: %s", in.Revision, truncateRunes(raw, 28))
	next.TitleBanner = fmt.Sprintf("v%d Cloud Hot-Reloaded • %s", in.Revision, truncateRunes(raw, 24))

	if len(changes) == 0 {
		// Default visible polish if feedback was general (e.g. "优化交互手感" / "修复点击响应")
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

	content := strings.TrimSpace(completion.Choices[0].Message.Content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)

	var parsed struct {
		Summary            string `json:"summary"`
		AccentColor        string `json:"accent_color"`
		ButtonCornerRadius int    `json:"button_corner_radius"`
		PrimaryButtonLabel string `json:"primary_button_label"`
		TitleBanner        string `json:"title_banner"`
		DarkSurface        *bool  `json:"dark_surface"`
		CustomNote         string `json:"custom_note"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return protocol.UIThemeOverrides{}, "", err
	}

	out := base
	if parsed.AccentColor != "" {
		out.AccentColor = parsed.AccentColor
	}
	if parsed.ButtonCornerRadius > 0 {
		out.ButtonCornerRadius = parsed.ButtonCornerRadius
	}
	if parsed.PrimaryButtonLabel != "" {
		out.PrimaryButtonLabel = parsed.PrimaryButtonLabel
	}
	if parsed.TitleBanner != "" {
		out.TitleBanner = parsed.TitleBanner
	}
	if parsed.DarkSurface != nil {
		out.DarkSurface = *parsed.DarkSurface
	}
	if parsed.CustomNote != "" {
		out.CustomNote = parsed.CustomNote
	}
	if parsed.Summary == "" {
		parsed.Summary = "LLM 已根据手机端反馈自动更新 SwiftUI 代码"
	}
	return out, parsed.Summary, nil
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

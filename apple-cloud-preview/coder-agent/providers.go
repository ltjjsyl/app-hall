package coderagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

// CommandRunner runs external coding CLI agents (claude, codex, antigravity) inside a specific workspace directory.
type CommandRunner func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

func defaultCLIRunner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	return cmd.CombinedOutput()
}

// BuildClaudeCodeCommand builds the non-interactive Anthropic Claude Code CLI invocation
// for isolated multi-file code editing in a cloud iteration workspace.
func BuildClaudeCodeCommand(cfg Config, workspaceDir, prompt string) ([]string, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("claude-code prompt must not be empty")
	}
	bin := strings.TrimSpace(cfg.ClaudeCodeBin)
	if bin == "" {
		bin = "claude"
	}
	args := []string{
		bin,
		"-p", prompt,
		"--output-format", "json",
		"--allowedTools", "Read,Edit,Write,Bash",
	}
	if strings.TrimSpace(cfg.ClaudeModel) != "" {
		args = append(args, "--model", strings.TrimSpace(cfg.ClaudeModel))
	}
	_ = workspaceDir // passed as cmd.Dir to avoid shell/flag ambiguity
	return args, nil
}

// BuildCodexCommand builds the non-interactive OpenAI Codex CLI invocation (`codex exec --full-auto`).
func BuildCodexCommand(cfg Config, workspaceDir, prompt string) ([]string, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("codex prompt must not be empty")
	}
	if strings.HasPrefix(workspaceDir, "-") {
		return nil, errors.New("codex workspaceDir must not start with '-'")
	}
	bin := strings.TrimSpace(cfg.CodexBin)
	if bin == "" {
		bin = "codex"
	}
	args := []string{
		bin,
		"exec",
		"--full-auto",
	}
	if workspaceDir != "" {
		args = append(args, "--cd", workspaceDir)
	}
	if strings.TrimSpace(cfg.CodexModel) != "" {
		args = append(args, "--model", strings.TrimSpace(cfg.CodexModel))
	}
	args = append(args, prompt)
	return args, nil
}

// BuildAntigravityCommand builds the Antigravity (反重力) CLI / Bridge invocation for cloud workspace edits.
func BuildAntigravityCommand(cfg Config, workspaceDir, prompt string) ([]string, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("antigravity prompt must not be empty")
	}
	if strings.HasPrefix(workspaceDir, "-") {
		return nil, errors.New("antigravity workspaceDir must not start with '-'")
	}
	bin := strings.TrimSpace(cfg.AntigravityBin)
	if bin == "" {
		bin = "antigravity"
	}
	args := []string{
		bin,
		"agent",
		"--workspace", workspaceDir,
		"--output", "json",
		"--prompt", prompt,
	}
	return args, nil
}

// buildAgentPrompt constructs the structured multimodal prompt shared by Claude Code, Codex, and Antigravity.
func buildAgentPrompt(in PatchInput, workspaceDir string) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("You are editing an Apple %s app named %q in workspace %s (target revision v%d).\n",
		in.Platform, in.AppName, workspaceDir, in.Revision))
	b.WriteString(fmt.Sprintf("Mobile Preview Feedback: %s\n", in.Feedback.Comment))
	if in.Feedback.ElementID != "" {
		b.WriteString(fmt.Sprintf("Target UI Element: %s (%s)\n", in.Feedback.ElementID, in.Feedback.ElementLabel))
	}
	if in.Feedback.Annotation != nil {
		b.WriteString(fmt.Sprintf("Annotated Region (normalized): x=%.3f y=%.3f w=%.3f h=%.3f\n",
			in.Feedback.Annotation.X, in.Feedback.Annotation.Y, in.Feedback.Annotation.W, in.Feedback.Annotation.H))
	}
	if len(in.Feedback.RecentLogs) > 0 {
		b.WriteString("Recent Device os_log:\n")
		for _, l := range in.Feedback.RecentLogs {
			b.WriteString("  " + l + "\n")
		}
	}
	if in.CompilerStderr != "" {
		b.WriteString("PREVIOUS BUILD FAILED! Fix this compiler stderr:\n")
		b.WriteString(in.CompilerStderr + "\n")
	}
	b.WriteString("Edit Sources/ContentView.swift directly and return a JSON summary with keys: summary, accent_color, button_corner_radius, primary_button_label, title_banner, dark_surface.")
	return b.String()
}

type parsedAgentJSON struct {
	Summary            string `json:"summary"`
	Result             string `json:"result"` // Claude Code `--output-format json` wraps text in `result`
	AccentColor        string `json:"accent_color"`
	ButtonCornerRadius int    `json:"button_corner_radius"`
	PrimaryButtonLabel string `json:"primary_button_label"`
	TitleBanner        string `json:"title_banner"`
	DarkSurface        *bool  `json:"dark_surface"`
	CustomNote         string `json:"custom_note"`
	SwiftSource        string `json:"swift_source"`
	UnifiedDiff        string `json:"unified_diff"`
}

func applyParsedJSONToTheme(base protocol.UIThemeOverrides, p parsedAgentJSON) protocol.UIThemeOverrides {
	out := base
	if p.AccentColor != "" {
		out.AccentColor = p.AccentColor
	}
	if p.ButtonCornerRadius > 0 {
		out.ButtonCornerRadius = p.ButtonCornerRadius
	}
	if p.PrimaryButtonLabel != "" {
		out.PrimaryButtonLabel = p.PrimaryButtonLabel
	}
	if p.TitleBanner != "" {
		out.TitleBanner = p.TitleBanner
	}
	if p.DarkSurface != nil {
		out.DarkSurface = *p.DarkSurface
	}
	if p.CustomNote != "" {
		out.CustomNote = p.CustomNote
	}
	return out
}

func parseFlexibleAgentJSON(raw string) (parsedAgentJSON, bool) {
	clean := strings.TrimSpace(raw)
	clean = strings.TrimPrefix(clean, "```json")
	clean = strings.TrimPrefix(clean, "```")
	clean = strings.TrimSuffix(clean, "```")
	clean = strings.TrimSpace(clean)

	var p parsedAgentJSON
	if err := json.Unmarshal([]byte(clean), &p); err == nil {
		// Claude Code `--output-format json` may return {"result": "{...json...}"}
		if p.Summary == "" && p.AccentColor == "" && p.Result != "" {
			if inner, ok := parseFlexibleAgentJSON(p.Result); ok {
				return inner, true
			}
			p.Summary = strings.TrimSpace(p.Result)
		}
		return p, true
	}

	// Fallback: locate outermost JSON object in mixed CLI stdout
	start := strings.IndexByte(clean, '{')
	end := strings.LastIndexByte(clean, '}')
	if start >= 0 && end > start {
		if err := json.Unmarshal([]byte(clean[start:end+1]), &p); err == nil {
			if p.Summary == "" && p.Result != "" {
				p.Summary = strings.TrimSpace(p.Result)
			}
			return p, true
		}
	}
	return parsedAgentJSON{}, false
}

var (
	swiftAccentRe = regexp.MustCompile(`accentHex\s*=\s*"(#[0-9a-fA-F]{6})"`)
	swiftRadiusRe = regexp.MustCompile(`buttonRadius\s*:\s*CGFloat\s*=\s*(\d+)`)
	swiftDarkRe   = regexp.MustCompile(`darkSurfaceEnabled\s*:\s*Bool\s*=\s*(true|false)`)
	swiftButtonRe = regexp.MustCompile(`Button\("([^"]+)"\)`)
)

// extractThemeFromSwiftSource inspects an edited ContentView.swift on disk so CLI agents
// that edit files directly without echoing JSON still synchronize live mobile preview visuals.
func extractThemeFromSwiftSource(src string, base protocol.UIThemeOverrides) protocol.UIThemeOverrides {
	out := base
	if m := swiftAccentRe.FindStringSubmatch(src); len(m) == 2 {
		out.AccentColor = m[1]
	}
	if m := swiftRadiusRe.FindStringSubmatch(src); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 {
			out.ButtonCornerRadius = v
		}
	}
	if m := swiftDarkRe.FindStringSubmatch(src); len(m) == 2 {
		out.DarkSurface = m[1] == "true"
	}
	if m := swiftButtonRe.FindStringSubmatch(src); len(m) == 2 {
		out.PrimaryButtonLabel = m[1]
	}
	return out
}

// executeCLICoder runs Claude Code, Codex, or Antigravity CLI inside the cloud workspace,
// captures any real file modifications made to Sources/ContentView.swift, and returns the patch.
func (e *Engine) executeCLICoder(
	ctx context.Context,
	provider string,
	workspaceDir string,
	swiftFile string,
	cmdArgs []string,
	in PatchInput,
	baseTheme protocol.UIThemeOverrides,
	beforeSrc string,
) (protocol.UIThemeOverrides, string, string, error) {
	if len(cmdArgs) == 0 {
		return baseTheme, "", "", errors.New("empty CLI command")
	}
	if e.cfg.CommandRunner == nil {
		if _, err := e.lookPath(cmdArgs[0]); err != nil {
			return baseTheme, "", "", fmt.Errorf("%s CLI binary %q not found in PATH", provider, cmdArgs[0])
		}
	}

	outBytes, err := e.runCLI(ctx, workspaceDir, cmdArgs[0], cmdArgs[1:]...)
	if err != nil {
		return baseTheme, "", "", fmt.Errorf("%s CLI exited with error: %v (%s)", provider, err, truncateRunes(string(outBytes), 180))
	}

	nextTheme := baseTheme
	summary := fmt.Sprintf("%s 已在云端工作区完成代码修改", provider)
	var afterSrc string

	if parsed, ok := parseFlexibleAgentJSON(string(outBytes)); ok {
		nextTheme = applyParsedJSONToTheme(nextTheme, parsed)
		if parsed.Summary != "" {
			summary = parsed.Summary
		}
		if parsed.SwiftSource != "" {
			afterSrc = parsed.SwiftSource
		}
	}

	// Read real file changes written on disk by Claude Code / Codex / Antigravity CLI!
	if swiftFile != "" {
		if diskBytes, readErr := os.ReadFile(swiftFile); readErr == nil {
			diskSrc := string(diskBytes)
			if diskSrc != beforeSrc {
				afterSrc = diskSrc
				nextTheme = extractThemeFromSwiftSource(diskSrc, nextTheme)
			}
		}
	}

	return nextTheme, summary, afterSrc, nil
}

// callClaudeAPI invokes the native Anthropic Messages API (`POST /v1/messages`),
// including multimodal base64 PNG screenshot input when captured from the mobile previewer.
func (e *Engine) callClaudeAPI(
	ctx context.Context,
	in PatchInput,
	base protocol.UIThemeOverrides,
	currentSrc string,
) (protocol.UIThemeOverrides, string, error) {
	if e.cfg.AnthropicAPIKey == "" {
		return base, "", errors.New("ANTHROPIC_API_KEY not configured")
	}

	baseURL := strings.TrimRight(e.cfg.AnthropicBaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	endpoint := baseURL + "/v1/messages"
	if strings.HasSuffix(baseURL, "/v1") {
		endpoint = baseURL + "/messages"
	}

	model := strings.TrimSpace(e.cfg.ClaudeModel)
	if model == "" {
		model = "claude-3-7-sonnet-latest"
	}

	contentBlocks := make([]map[string]any, 0, 2)
	if strings.HasPrefix(in.Feedback.ScreenshotDataURL, "data:image/") {
		if comma := strings.IndexByte(in.Feedback.ScreenshotDataURL, ','); comma > 0 {
			meta := in.Feedback.ScreenshotDataURL[len("data:"):comma]
			mediaType := strings.Split(meta, ";")[0]
			b64Data := in.Feedback.ScreenshotDataURL[comma+1:]
			if b64Data != "" {
				contentBlocks = append(contentBlocks, map[string]any{
					"type": "image",
					"source": map[string]string{
						"type":       "base64",
						"media_type": mediaType,
						"data":       b64Data,
					},
				})
			}
		}
	}
	contentBlocks = append(contentBlocks, map[string]any{
		"type": "text",
		"text": buildAgentPrompt(in, "(in-memory)") + "\n\nCurrent Sources/ContentView.swift:\n" + currentSrc,
	})

	payload := map[string]any{
		"model":      model,
		"max_tokens": 1024,
		"system":     `You are Claude acting as a SwiftUI cloud coding agent. Return ONLY valid JSON: {"summary": string, "accent_color": "#rrggbb", "button_corner_radius": integer, "primary_button_label": string, "title_banner": string, "dark_surface": boolean, "custom_note": string}.`,
		"messages": []map[string]any{
			{"role": "user", "content": contentBlocks},
		},
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return base, "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return base, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", e.cfg.AnthropicAPIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := e.cfg.HTTPClient.Do(req)
	if err != nil {
		return base, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return base, "", fmt.Errorf("anthropic HTTP %d: %s", resp.StatusCode, string(body))
	}

	var anthropicResp struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&anthropicResp); err != nil {
		return base, "", err
	}
	var text strings.Builder
	for _, blk := range anthropicResp.Content {
		if blk.Type == "text" {
			text.WriteString(blk.Text)
		}
	}
	parsed, ok := parseFlexibleAgentJSON(text.String())
	if !ok {
		return base, "", errors.New("anthropic response did not contain valid JSON patch")
	}
	summary := parsed.Summary
	if summary == "" {
		summary = "Claude 已根据手机反馈与视觉上下文自动更新 SwiftUI 代码"
	}
	return applyParsedJSONToTheme(base, parsed), summary, nil
}

// callAntigravityWebhook sends structured feedback, workspace path, screenshot, and compiler stderr
// to an Antigravity (反重力) Bridge/Webhook endpoint and applies the returned patch.
func (e *Engine) callAntigravityWebhook(
	ctx context.Context,
	workspaceDir string,
	in PatchInput,
	base protocol.UIThemeOverrides,
	currentSrc string,
) (protocol.UIThemeOverrides, string, string, string, error) {
	if e.cfg.AntigravityWebhook == "" {
		return base, "", "", "", errors.New("APPHALL_ANTIGRAVITY_WEBHOOK not configured")
	}

	payload := map[string]any{
		"workspace_dir":       workspaceDir,
		"app_name":            in.AppName,
		"platform":            in.Platform,
		"revision":            in.Revision,
		"comment":             in.Feedback.Comment,
		"element_id":          in.Feedback.ElementID,
		"element_label":       in.Feedback.ElementLabel,
		"annotation":          in.Feedback.Annotation,
		"recent_logs":         in.Feedback.RecentLogs,
		"screenshot_data_url": in.Feedback.ScreenshotDataURL,
		"compiler_stderr":     in.CompilerStderr,
		"current_source":      currentSrc,
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return base, "", "", "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.cfg.AntigravityWebhook, bytes.NewReader(rawBody))
	if err != nil {
		return base, "", "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.cfg.AntigravityToken != "" {
		req.Header.Set("Authorization", "Bearer "+e.cfg.AntigravityToken)
	}

	resp, err := e.cfg.HTTPClient.Do(req)
	if err != nil {
		return base, "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return base, "", "", "", fmt.Errorf("antigravity webhook HTTP %d: %s", resp.StatusCode, string(body))
	}

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return base, "", "", "", err
	}
	parsed, ok := parseFlexibleAgentJSON(string(rawResp))
	if !ok {
		return base, "", "", "", errors.New("antigravity webhook returned invalid JSON")
	}
	summary := parsed.Summary
	if summary == "" {
		summary = "Antigravity (反重力) 已完成云端代码修改"
	}
	return applyParsedJSONToTheme(base, parsed), summary, parsed.SwiftSource, parsed.UnifiedDiff, nil
}

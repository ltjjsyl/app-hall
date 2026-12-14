package coderagent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

func TestDeterministicSwiftUIPatcherAndUnifiedDiff(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := DefaultConfig()
	cfg.DefaultProvider = protocol.CoderProviderBuiltin
	cfg.WorkspaceRoot = tmpDir

	eng := NewEngine(cfg)
	if eng.BackendName() != "builtin-swiftui-coder" {
		t.Fatalf("expected builtin-swiftui-coder, got %s", eng.BackendName())
	}

	out, err := eng.GeneratePatch(context.Background(), PatchInput{
		AppName:  "FinPulse iOS",
		Platform: protocol.PlatformIOS,
		Revision: 2,
		Feedback: protocol.FeedbackRequest{
			BuildID:   "bld-ios-finpulse",
			Comment:   "把主按钮改成翡翠绿大圆角，切换到深色模式，文案改为「立即确认支付」",
			ElementID: "btn_pulse_action",
		},
	})
	if err != nil {
		t.Fatalf("GeneratePatch failed: %v", err)
	}

	if out.Overrides.AccentColor != "#10b981" {
		t.Fatalf("expected emerald accent #10b981, got %q", out.Overrides.AccentColor)
	}
	if out.Overrides.ButtonCornerRadius != 24 {
		t.Fatalf("expected corner radius 24, got %d", out.Overrides.ButtonCornerRadius)
	}
	if !out.Overrides.DarkSurface {
		t.Fatalf("expected DarkSurface true")
	}
	if out.Overrides.PrimaryButtonLabel != "立即确认支付" {
		t.Fatalf("expected label '立即确认支付', got %q", out.Overrides.PrimaryButtonLabel)
	}
	if !strings.Contains(out.UnifiedDiff, "--- a/Sources/ContentView.swift") ||
		!strings.Contains(out.UnifiedDiff, "+    private let accentHex = \"#10b981\"") {
		t.Fatalf("unified diff missing expected SwiftUI changes:\n%s", out.UnifiedDiff)
	}

	writtenPath := filepath.Join(tmpDir, "bld-ios-finpulse", "Sources", "ContentView.swift")
	raw, err := os.ReadFile(writtenPath)
	if err != nil || !strings.Contains(string(raw), "立即确认支付") {
		t.Fatalf("expected updated SwiftUI file at %s, err=%v", writtenPath, err)
	}
}

func TestProviderCommandBuilders(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ClaudeModel = "claude-sonnet-4-5"
	cfg.CodexModel = "o4-mini"

	claudeCmd, err := BuildClaudeCodeCommand(cfg, "/tmp/ws/app", "fix button color")
	if err != nil {
		t.Fatalf("BuildClaudeCodeCommand failed: %v", err)
	}
	joinedClaude := strings.Join(claudeCmd, " ")
	if !strings.HasPrefix(joinedClaude, "claude -p fix button color --output-format json --allowedTools Read,Edit,Write,Bash --model claude-sonnet-4-5") {
		t.Fatalf("unexpected claude-code command: %s", joinedClaude)
	}

	codexCmd, err := BuildCodexCommand(cfg, "/tmp/ws/app", "fix layout")
	if err != nil {
		t.Fatalf("BuildCodexCommand failed: %v", err)
	}
	joinedCodex := strings.Join(codexCmd, " ")
	if joinedCodex != "codex exec --full-auto --cd /tmp/ws/app --model o4-mini fix layout" {
		t.Fatalf("unexpected codex command: %s", joinedCodex)
	}
	if _, err := BuildCodexCommand(cfg, "--evil", "fix"); err == nil {
		t.Fatalf("expected leading '-' workspace rejected in BuildCodexCommand")
	}

	agCmd, err := BuildAntigravityCommand(cfg, "/tmp/ws/app", "polish dark mode")
	if err != nil {
		t.Fatalf("BuildAntigravityCommand failed: %v", err)
	}
	joinedAG := strings.Join(agCmd, " ")
	if joinedAG != "antigravity agent --workspace /tmp/ws/app --output json --prompt polish dark mode" {
		t.Fatalf("unexpected antigravity command: %s", joinedAG)
	}
}

func TestClaudeCodeCLIRunnerAndRealWorkspaceDiff(t *testing.T) {
	tmpDir := t.TempDir()
	var sawBin string
	var sawPrompt string

	cfg := DefaultConfig()
	cfg.DefaultProvider = protocol.CoderProviderClaudeCode
	cfg.StrictProvider = true
	cfg.WorkspaceRoot = tmpDir
	cfg.CommandRunner = func(_ context.Context, dir, name string, args ...string) ([]byte, error) {
		sawBin = name
		sawPrompt = strings.Join(args, " ")
		// Simulate Claude Code editing Sources/ContentView.swift directly on disk!
		swiftPath := filepath.Join(dir, "Sources", "ContentView.swift")
		raw, err := os.ReadFile(swiftPath)
		if err != nil {
			return nil, err
		}
		edited := strings.ReplaceAll(string(raw), `"#0071e3"`, `"#10b981"`)
		edited = strings.ReplaceAll(edited, `buttonRadius: CGFloat = 13`, `buttonRadius: CGFloat = 22`)
		edited = strings.ReplaceAll(edited, `Button("+ 触发实时数据脉冲")`, `Button("Claude 已重构")`)
		if err := os.WriteFile(swiftPath, []byte(edited), 0o644); err != nil {
			return nil, err
		}
		return []byte(`{"result":"{\"summary\":\"Claude Code 直接重构了 ContentView.swift 主按钮样式\"}"}`), nil
	}

	eng := NewEngine(cfg)
	out, err := eng.GeneratePatch(context.Background(), PatchInput{
		AppName:  "FinPulse iOS",
		Platform: protocol.PlatformIOS,
		Revision: 2,
		Feedback: protocol.FeedbackRequest{
			BuildID:       "bld-claude-test",
			CoderProvider: protocol.CoderProviderClaudeCode,
			Comment:       "用 Claude Code 优化按钮样式",
			ElementID:     "btn_pulse_action",
		},
	})
	if err != nil {
		t.Fatalf("Claude Code GeneratePatch failed: %v", err)
	}
	if sawBin != "claude" || !strings.Contains(sawPrompt, "btn_pulse_action") {
		t.Fatalf("unexpected claude invocation: bin=%q args=%q", sawBin, sawPrompt)
	}
	if out.Backend != protocol.CoderProviderClaudeCode {
		t.Fatalf("expected backend claude-code, got %s", out.Backend)
	}
	if out.Overrides.AccentColor != "#10b981" || out.Overrides.ButtonCornerRadius != 22 || out.Overrides.PrimaryButtonLabel != "Claude 已重构" {
		t.Fatalf("expected overrides synced from edited Swift file on disk, got %+v", out.Overrides)
	}
	if !strings.Contains(out.UnifiedDiff, `+            Button("Claude 已重构") {`) {
		t.Fatalf("expected real disk diff in UnifiedDiff:\n%s", out.UnifiedDiff)
	}
}

func TestCodexCLIRunnerWithSelfHealingStderr(t *testing.T) {
	tmpDir := t.TempDir()
	var sawStderrInPrompt bool

	cfg := DefaultConfig()
	cfg.StrictProvider = true
	cfg.WorkspaceRoot = tmpDir
	cfg.CommandRunner = func(_ context.Context, dir, name string, args ...string) ([]byte, error) {
		if name != "codex" {
			t.Fatalf("expected codex binary, got %s", name)
		}
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "cannot convert value") {
			sawStderrInPrompt = true
		}
		return []byte(`{"summary":"Codex CLI 修复编译报错并应用琥珀橙主题","accent_color":"#f59e0b","button_corner_radius":20,"primary_button_label":"Codex 确认","dark_surface":true}`), nil
	}

	eng := NewEngine(cfg)
	out, err := eng.GeneratePatch(context.Background(), PatchInput{
		AppName:        "DeskFlow Studio",
		Platform:       protocol.PlatformMacOS,
		Revision:       2,
		CompilerStderr: "ContentView.swift:12: error: cannot convert value of type 'String'",
		Feedback: protocol.FeedbackRequest{
			BuildID:       "bld-codex-test",
			CoderProvider: protocol.CoderProviderCodex,
			Comment:       "用 Codex 修复并改成深色橙",
		},
	})
	if err != nil {
		t.Fatalf("Codex GeneratePatch failed: %v", err)
	}
	if !sawStderrInPrompt {
		t.Fatalf("expected CompilerStderr passed to codex exec prompt")
	}
	if out.Backend != protocol.CoderProviderCodex || out.Overrides.AccentColor != "#f59e0b" || !out.Overrides.DarkSurface {
		t.Fatalf("unexpected codex output: backend=%s overrides=%+v", out.Backend, out.Overrides)
	}
}

func TestNativeAnthropicClaudeAPI(t *testing.T) {
	var sawKey, sawVersion string
	var sawImageBlock bool

	mockAnthropic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawKey = r.Header.Get("x-api-key")
		sawVersion = r.Header.Get("anthropic-version")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		if strings.Contains(string(raw), `"type":"image"`) {
			sawImageBlock = true
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []map[string]string{
				{
					"type": "text",
					"text": `{"summary":"Claude 多模态识别截图并改用警示红胶囊按钮","accent_color":"#e11d48","button_corner_radius":24,"primary_button_label":"Claude 视觉修复"}`,
				},
			},
		})
	}))
	defer mockAnthropic.Close()

	cfg := DefaultConfig()
	cfg.StrictProvider = true
	cfg.AnthropicBaseURL = mockAnthropic.URL
	cfg.AnthropicAPIKey = "sk-ant-test-key"
	cfg.WorkspaceRoot = t.TempDir()

	eng := NewEngine(cfg)
	out, err := eng.GeneratePatch(context.Background(), PatchInput{
		AppName:  "FinPulse iOS",
		Platform: protocol.PlatformIOS,
		Revision: 2,
		Feedback: protocol.FeedbackRequest{
			BuildID:           "bld-claude-api",
			CoderProvider:     protocol.CoderProviderClaudeAPI,
			Comment:           "看截图改一下主按钮",
			ScreenshotDataURL: "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
		},
	})
	if err != nil {
		t.Fatalf("Claude API GeneratePatch failed: %v", err)
	}
	if sawKey != "sk-ant-test-key" || sawVersion != "2023-06-01" || !sawImageBlock {
		t.Fatalf("expected Anthropic headers & multimodal image block, key=%q ver=%q img=%v", sawKey, sawVersion, sawImageBlock)
	}
	if out.Overrides.AccentColor != "#e11d48" || out.Overrides.PrimaryButtonLabel != "Claude 视觉修复" {
		t.Fatalf("unexpected Claude API patch overrides: %+v", out.Overrides)
	}
}

func TestAntigravityWebhookAndCLIBridge(t *testing.T) {
	// 1. Test Antigravity (反重力) Bridge Webhook mode
	var sawBearer string
	var sawWorkspace bool
	mockAG := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawBearer = r.Header.Get("Authorization")
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if ws, ok := payload["workspace_dir"].(string); ok && ws != "" {
			sawWorkspace = true
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"summary":              "Antigravity 反重力 Agent 完成云端视觉重构",
			"accent_color":         "#0284c7",
			"button_corner_radius": 24,
			"primary_button_label": "反重力已优化",
			"dark_surface":         true,
		})
	}))
	defer mockAG.Close()

	cfg := DefaultConfig()
	cfg.StrictProvider = true
	cfg.AntigravityWebhook = mockAG.URL
	cfg.AntigravityToken = "agy-secret-token"
	cfg.WorkspaceRoot = t.TempDir()

	eng := NewEngine(cfg)
	out, err := eng.GeneratePatch(context.Background(), PatchInput{
		AppName:  "FinPulse iOS",
		Platform: protocol.PlatformIOS,
		Revision: 2,
		Feedback: protocol.FeedbackRequest{
			BuildID:       "bld-agy-webhook",
			CoderProvider: protocol.CoderProviderAntigravity,
			Comment:       "用反重力优化深色天海蓝主题",
		},
	})
	if err != nil {
		t.Fatalf("Antigravity webhook failed: %v", err)
	}
	if sawBearer != "Bearer agy-secret-token" || !sawWorkspace {
		t.Fatalf("expected bearer token and workspace_dir sent to antigravity webhook")
	}
	if out.Backend != "antigravity-webhook" || out.Overrides.AccentColor != "#0284c7" || out.Overrides.PrimaryButtonLabel != "反重力已优化" {
		t.Fatalf("unexpected antigravity webhook output: backend=%s overrides=%+v", out.Backend, out.Overrides)
	}

	// 2. Test Antigravity (反重力) CLI mode when webhook is unset
	cliCfg := DefaultConfig()
	cliCfg.StrictProvider = true
	cliCfg.AntigravityWebhook = ""
	cliCfg.AntigravityBin = "antigravity"
	cliCfg.WorkspaceRoot = t.TempDir()
	cliCfg.CommandRunner = func(_ context.Context, dir, name string, args ...string) ([]byte, error) {
		if name != "antigravity" {
			t.Fatalf("expected antigravity CLI, got %s", name)
		}
		return []byte(`{"summary":"Antigravity CLI 修改完成","accent_color":"#10b981","button_corner_radius":18,"primary_button_label":"反重力 CLI 生效"}`), nil
	}
	cliEng := NewEngine(cliCfg)
	cliOut, err := cliEng.GeneratePatch(context.Background(), PatchInput{
		AppName:  "FinPulse iOS",
		Platform: protocol.PlatformIOS,
		Revision: 3,
		Feedback: protocol.FeedbackRequest{
			BuildID:       "bld-agy-cli",
			CoderProvider: protocol.CoderProviderAntigravity,
			Comment:       "用反重力 CLI 调整配色",
		},
	})
	if err != nil {
		t.Fatalf("Antigravity CLI failed: %v", err)
	}
	if cliOut.Backend != "antigravity-cli" || cliOut.Overrides.PrimaryButtonLabel != "反重力 CLI 生效" {
		t.Fatalf("unexpected antigravity CLI output: backend=%s overrides=%+v", cliOut.Backend, cliOut.Overrides)
	}
}

func TestOpenAICompatibleLLMClient(t *testing.T) {
	var sawAuth string
	var sawStderr bool
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		rawReq, _ := json.Marshal(req)
		if strings.Contains(string(rawReq), "cannot convert value of type") {
			sawStderr = true
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"content": `{"summary":"LLM 修复类型错误并更新橙色主题","accent_color":"#f59e0b","button_corner_radius":20,"primary_button_label":"马上体验","dark_surface":true}`,
					},
				},
			},
		})
	}))
	defer mockLLM.Close()

	cfg := DefaultConfig()
	cfg.DefaultProvider = protocol.CoderProviderOpenAICompat
	cfg.LLMBaseURL = mockLLM.URL
	cfg.LLMAPIKey = "sk-test-token"
	cfg.LLMModel = "test-coder-model"
	cfg.WorkspaceRoot = t.TempDir()

	eng := NewEngine(cfg)
	if eng.BackendName() != protocol.CoderProviderOpenAICompat {
		t.Fatalf("expected openai-compatible backend, got %s", eng.BackendName())
	}

	out, err := eng.GeneratePatch(context.Background(), PatchInput{
		AppName:        "DeskFlow Studio",
		Platform:       protocol.PlatformMacOS,
		Revision:       2,
		CompilerStderr: "ContentView.swift:12: error: cannot convert value of type 'String'",
		Feedback: protocol.FeedbackRequest{
			BuildID: "bld-mac-deskflow",
			Comment: "改成橙色主题",
		},
	})
	if err != nil {
		t.Fatalf("GeneratePatch via OpenAI-compatible mock failed: %v", err)
	}
	if sawAuth != "Bearer sk-test-token" || !sawStderr {
		t.Fatalf("expected bearer header & compiler stderr forwarded, auth=%q sawStderr=%v", sawAuth, sawStderr)
	}
	if out.Overrides.AccentColor != "#f59e0b" || out.Overrides.PrimaryButtonLabel != "马上体验" || !out.Overrides.DarkSurface {
		t.Fatalf("unexpected LLM overrides: %+v", out.Overrides)
	}
}

func TestListProvidersReadiness(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AnthropicAPIKey = "sk-ant-1"
	cfg.AntigravityWebhook = "https://antigravity.example/hook"
	cfg.LookPath = func(file string) (string, error) {
		if file == "claude" || file == "codex" {
			return "/usr/local/bin/" + file, nil
		}
		return "", os.ErrNotExist
	}

	eng := NewEngine(cfg)
	providers := eng.ListProviders()
	byID := make(map[string]protocol.CoderProviderInfo, len(providers))
	for _, p := range providers {
		byID[p.ID] = p
	}
	for _, required := range []string{
		protocol.CoderProviderClaudeCode,
		protocol.CoderProviderCodex,
		protocol.CoderProviderAntigravity,
		protocol.CoderProviderClaudeAPI,
		protocol.CoderProviderBuiltin,
	} {
		info, ok := byID[required]
		if !ok || !info.Configured {
			t.Fatalf("expected provider %s present and configured, got %+v", required, info)
		}
	}
}

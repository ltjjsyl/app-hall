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
	cfg.LLMBaseURL = ""
	cfg.LLMAPIKey = ""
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

	// Verify persisted workspace file
	writtenPath := filepath.Join(tmpDir, "bld-ios-finpulse", "Sources", "ContentView.swift")
	raw, err := os.ReadFile(writtenPath)
	if err != nil || !strings.Contains(string(raw), "立即确认支付") {
		t.Fatalf("expected updated SwiftUI file at %s, err=%v", writtenPath, err)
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
	cfg.LLMBaseURL = mockLLM.URL
	cfg.LLMAPIKey = "sk-test-token"
	cfg.LLMModel = "test-coder-model"
	cfg.WorkspaceRoot = t.TempDir()

	eng := NewEngine(cfg)
	if eng.BackendName() != "openai-compatible" {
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

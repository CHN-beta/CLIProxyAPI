package management

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/synthesizer"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestSetConfigAPIKeyExcludedAll(t *testing.T) {
	gotDisable := setConfigAPIKeyExcludedAll([]string{"gpt-5"}, true)
	if len(gotDisable) != 2 || gotDisable[0] != "gpt-5" || gotDisable[1] != "*" {
		t.Fatalf("unexpected disable list: %#v", gotDisable)
	}
	gotEnable := setConfigAPIKeyExcludedAll([]string{"gpt-5", "*"}, false)
	if len(gotEnable) != 1 || gotEnable[0] != "gpt-5" {
		t.Fatalf("unexpected enable list: %#v", gotEnable)
	}
}

func TestToggleConfigAPIKeyExcludedAll_XAI(t *testing.T) {
	cfg := &config.Config{
		XAIKey: []config.XAIKey{{
			APIKey:  "xai-test",
			BaseURL: "https://api.x.ai/v1",
		}},
	}
	idGen := synthesizer.NewStableIDGenerator()
	authID, _ := idGen.Next("xai:apikey", "xai-test", "https://api.x.ai/v1", "", "", "")
	auth := &coreauth.Auth{
		ID:       authID,
		Provider: "xai",
		Attributes: map[string]string{
			"api_key":  "xai-test",
			"base_url": "https://api.x.ai/v1",
			"source":   "config:xai[abc]",
		},
	}

	handled, errToggle := toggleConfigAPIKeyExcludedAll(cfg, auth, true)
	if errToggle != nil || !handled {
		t.Fatalf("toggle disable: handled=%v err=%v", handled, errToggle)
	}
	if len(cfg.XAIKey[0].ExcludedModels) != 1 || cfg.XAIKey[0].ExcludedModels[0] != "*" {
		t.Fatalf("excluded-models = %#v, want [*]", cfg.XAIKey[0].ExcludedModels)
	}
}

func TestToggleConfigAPIKeyExcludedAll_Meta(t *testing.T) {
	cfg := &config.Config{
		MetaKey: []config.MetaKey{{
			APIKey:  "meta-test",
			BaseURL: "https://api.meta.ai/v1",
		}},
	}
	idGen := synthesizer.NewStableIDGenerator()
	authID, _ := idGen.Next("meta:apikey", "meta-test", "https://api.meta.ai/v1", "", "", "")
	auth := &coreauth.Auth{
		ID:       authID,
		Provider: "meta",
		Attributes: map[string]string{
			"api_key":  "meta-test",
			"base_url": "https://api.meta.ai/v1",
			"source":   "config:meta[abc]",
		},
	}

	handled, errToggle := toggleConfigAPIKeyExcludedAll(cfg, auth, true)
	if errToggle != nil || !handled {
		t.Fatalf("toggle disable: handled=%v err=%v", handled, errToggle)
	}
	if len(cfg.MetaKey[0].ExcludedModels) != 1 || cfg.MetaKey[0].ExcludedModels[0] != "*" {
		t.Fatalf("excluded-models = %#v, want [*]", cfg.MetaKey[0].ExcludedModels)
	}
}

func TestToggleConfigAPIKeyExcludedAll_Codex(t *testing.T) {
	cfg := &config.Config{
		CodexKey: []config.CodexKey{{
			APIKey:  "sk-test",
			BaseURL: "https://example.com/v1",
		}},
	}
	idGen := synthesizer.NewStableIDGenerator()
	authID, _ := idGen.Next("codex:apikey", "sk-test", "https://example.com/v1", "", "", "")
	auth := &coreauth.Auth{
		ID:       authID,
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":  "sk-test",
			"base_url": "https://example.com/v1",
			"source":   "config:codex[abc]",
		},
	}

	handled, err := toggleConfigAPIKeyExcludedAll(cfg, auth, true)
	if err != nil || !handled {
		t.Fatalf("toggle disable: handled=%v err=%v", handled, err)
	}
	if len(cfg.CodexKey[0].ExcludedModels) != 1 || cfg.CodexKey[0].ExcludedModels[0] != "*" {
		t.Fatalf("expected excluded-models [*], got %#v", cfg.CodexKey[0].ExcludedModels)
	}

	handled, err = toggleConfigAPIKeyExcludedAll(cfg, auth, false)
	if err != nil || !handled {
		t.Fatalf("toggle enable: handled=%v err=%v", handled, err)
	}
	if len(cfg.CodexKey[0].ExcludedModels) != 0 {
		t.Fatalf("expected excluded-models cleared, got %#v", cfg.CodexKey[0].ExcludedModels)
	}
}

func TestToggleConfigAPIKeyExcludedAll_Vertex_NoBaseURL(t *testing.T) {
	cfg := &config.Config{
		VertexCompatAPIKey: []config.VertexCompatKey{{
			APIKey: "vertex-key-only",
		}},
	}
	idGen := synthesizer.NewStableIDGenerator()
	authID, _ := idGen.Next("vertex:apikey", "vertex-key-only", "", "")
	auth := &coreauth.Auth{
		ID:       authID,
		Provider: "vertex",
		Attributes: map[string]string{
			"auth_kind": "apikey",
			"api_key":   "vertex-key-only",
			"source":    "config:vertex[xyz]",
		},
	}

	handled, errToggle := toggleConfigAPIKeyExcludedAll(cfg, auth, true)
	if errToggle != nil || !handled {
		t.Fatalf("toggle disable: handled=%v err=%v", handled, errToggle)
	}
	if len(cfg.VertexCompatAPIKey[0].ExcludedModels) != 1 || cfg.VertexCompatAPIKey[0].ExcludedModels[0] != "*" {
		t.Fatalf("excluded-models = %#v, want [*]", cfg.VertexCompatAPIKey[0].ExcludedModels)
	}
}

func TestToggleConfigAPIKeyExcludedAll_EmptyKeyWithBaseURL(t *testing.T) {
	cfg := &config.Config{
		ClaudeKey: []config.ClaudeKey{{
			APIKey:  "",
			BaseURL: "https://custom-claude.example.com",
		}},
		GeminiKey: []config.GeminiKey{{
			APIKey:  "   ",
			BaseURL: "https://custom-gemini.example.com",
		}},
	}
	idGen := synthesizer.NewStableIDGenerator()
	claudeID, _ := idGen.Next("claude:apikey", "", "https://custom-claude.example.com", "", "", "")
	geminiID, _ := idGen.Next("gemini:apikey", "", "https://custom-gemini.example.com", "", "", "")

	claudeAuth := &coreauth.Auth{
		ID:       claudeID,
		Provider: "claude",
		Attributes: map[string]string{
			"auth_kind": "apikey",
			"base_url":  "https://custom-claude.example.com",
			"source":    "config:claude[abc]",
		},
	}
	geminiAuth := &coreauth.Auth{
		ID:       geminiID,
		Provider: "gemini",
		Attributes: map[string]string{
			"auth_kind": "apikey",
			"base_url":  "https://custom-gemini.example.com",
			"source":    "config:gemini[def]",
		},
	}

	handled, err := toggleConfigAPIKeyExcludedAll(cfg, claudeAuth, true)
	if err != nil || !handled {
		t.Fatalf("toggle claude: handled=%v err=%v", handled, err)
	}
	if len(cfg.ClaudeKey[0].ExcludedModels) != 1 || cfg.ClaudeKey[0].ExcludedModels[0] != "*" {
		t.Fatalf("claude excluded-models = %#v, want [*]", cfg.ClaudeKey[0].ExcludedModels)
	}

	handled, err = toggleConfigAPIKeyExcludedAll(cfg, geminiAuth, true)
	if err != nil || !handled {
		t.Fatalf("toggle gemini: handled=%v err=%v", handled, err)
	}
	if len(cfg.GeminiKey[0].ExcludedModels) != 1 || cfg.GeminiKey[0].ExcludedModels[0] != "*" {
		t.Fatalf("gemini excluded-models = %#v, want [*]", cfg.GeminiKey[0].ExcludedModels)
	}
}

func TestToggleConfigAPIKeyExcludedAll_OpenAICompatibility(t *testing.T) {
	cfg := &config.Config{
		OpenAICompatibility: []config.OpenAICompatibility{
			{
				Name:    "keyed-provider",
				BaseURL: "https://keyed.example.com/v1",
				APIKeyEntries: []config.OpenAICompatibilityAPIKey{
					{APIKey: "sk-compat-1"},
				},
			},
			{
				Name:    "keyless-provider",
				BaseURL: "http://127.0.0.1:11434/v1",
			},
		},
	}

	auths, err := synthesizer.NewConfigSynthesizer().Synthesize(&synthesizer.SynthesisContext{
		Config:      cfg,
		Now:         time.Now(),
		IDGenerator: synthesizer.NewStableIDGenerator(),
	})
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	if len(auths) != 2 {
		t.Fatalf("expected 2 synthesized auths, got %d", len(auths))
	}

	for idx, auth := range auths {
		if !coreauth.IsConfigAPIKeyAuth(auth) {
			t.Fatalf("auth[%d] (%s) expected IsConfigAPIKeyAuth=true", idx, auth.ID)
		}
		handled, errToggle := toggleConfigAPIKeyExcludedAll(cfg, auth, true)
		if errToggle != nil || !handled {
			t.Fatalf("disable auth[%d]: handled=%v err=%v", idx, handled, errToggle)
		}
		if !cfg.OpenAICompatibility[idx].Disabled {
			t.Fatalf("entry[%d] expected Disabled=true after disable", idx)
		}

		handled, errToggle = toggleConfigAPIKeyExcludedAll(cfg, auth, false)
		if errToggle != nil || !handled {
			t.Fatalf("re-enable auth[%d]: handled=%v err=%v", idx, handled, errToggle)
		}
		if cfg.OpenAICompatibility[idx].Disabled {
			t.Fatalf("entry[%d] expected Disabled=false after re-enable", idx)
		}
	}
}

func TestPatchAuthFileStatus_OpenAICompatibility_KeyedAndKeyless(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("MANAGEMENT_PASSWORD", "")

	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")
	initialYAML := `openai-compatibility:
  - name: keyed-compat
    base-url: https://keyed.example.com/v1
    api-key-entries:
      - api-key: sk-compat-key
  - name: keyless-compat
    base-url: http://127.0.0.1:11434/v1
`
	if err := os.WriteFile(configPath, []byte(initialYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	manager := coreauth.NewManager(nil, nil, nil)
	syncAuths := func(c *config.Config) []*coreauth.Auth {
		t.Helper()
		auths, errSynth := synthesizer.NewConfigSynthesizer().Synthesize(&synthesizer.SynthesisContext{
			Config:      c,
			Now:         time.Now(),
			IDGenerator: synthesizer.NewStableIDGenerator(),
		})
		if errSynth != nil {
			t.Fatalf("synthesize: %v", errSynth)
		}
		for _, a := range auths {
			if _, ok := manager.GetByID(a.ID); ok {
				if _, errUpd := manager.Update(context.Background(), a); errUpd != nil {
					t.Fatalf("update auth %s: %v", a.ID, errUpd)
				}
			} else {
				if _, errReg := manager.Register(context.Background(), a); errReg != nil {
					t.Fatalf("register auth %s: %v", a.ID, errReg)
				}
			}
		}
		return auths
	}

	initialAuths := syncAuths(cfg)
	if len(initialAuths) != 2 {
		t.Fatalf("expected 2 auths, got %d", len(initialAuths))
	}

	h := NewHandler(cfg, configPath, manager)

	patchStatus := func(path, name string, disabled bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		body := fmt.Sprintf(`{"name":%q,"disabled":%t}`, name, disabled)
		req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		ctx.Request = req
		h.PatchAuthFileStatus(ctx)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH %s (%s disabled=%t) status=%d want=200 body=%s", path, name, disabled, rec.Code, rec.Body.String())
		}
	}

	for idx, auth := range initialAuths {
		// 1. Disable via /v8/management/credentials/status
		patchStatus("/v8/management/credentials/status", auth.ID, true)

		persisted, errLoad := config.LoadConfig(configPath)
		if errLoad != nil {
			t.Fatalf("reload config after disable[%d]: %v", idx, errLoad)
		}
		if !persisted.OpenAICompatibility[idx].Disabled {
			t.Fatalf("persisted entry[%d] expected disabled=true", idx)
		}

		// Simulate watcher resync after config save: disabled auth stays in manager.
		resynced := syncAuths(persisted)
		if !resynced[idx].Disabled || resynced[idx].Status != coreauth.StatusDisabled {
			t.Fatalf("resynced auth[%d] disabled=%v status=%s, want true/disabled", idx, resynced[idx].Disabled, resynced[idx].Status)
		}

		// 2. Re-enable via /v0/management/auth-files/status
		patchStatus("/v0/management/auth-files/status", auth.ID, false)

		persisted, errLoad = config.LoadConfig(configPath)
		if errLoad != nil {
			t.Fatalf("reload config after re-enable[%d]: %v", idx, errLoad)
		}
		if persisted.OpenAICompatibility[idx].Disabled {
			t.Fatalf("persisted entry[%d] expected disabled=false", idx)
		}
		syncAuths(persisted)
	}
}

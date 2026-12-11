package cliproxy

import (
	"context"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestRegisterConfigAPIKeyAuths_OpenAICompatibility_DisableReenableAndDelete(t *testing.T) {
	ctx := context.Background()
	modelID := "test-openai-compat-disable-model"

	cfg := &config.Config{
		OpenAICompatibility: []config.OpenAICompatibility{
			{
				Name:    "compat-test",
				BaseURL: "https://compat.example.com/v1",
				Models: []config.OpenAICompatibilityModel{
					{Name: modelID},
				},
				APIKeyEntries: []config.OpenAICompatibilityAPIKey{
					{APIKey: "sk-compat-test"},
				},
			},
		},
	}

	manager := coreauth.NewManager(nil, nil, nil)
	svc := &Service{
		cfg:         cfg,
		coreManager: manager,
	}

	// 1. Register enabled openai-compatibility auth and verify model is registered.
	svc.registerConfigAPIKeyAuths(ctx, cfg)
	auths := manager.List()
	if len(auths) != 1 {
		t.Fatalf("expected 1 auth after initial register, got %d", len(auths))
	}
	authID := auths[0].ID
	t.Cleanup(func() {
		GlobalModelRegistry().UnregisterClient(authID)
	})
	if auths[0].Disabled || auths[0].Status != coreauth.StatusActive {
		t.Fatalf("expected active auth, got disabled=%v status=%s", auths[0].Disabled, auths[0].Status)
	}
	if !GlobalModelRegistry().ClientSupportsModel(authID, modelID) {
		t.Fatalf("expected model %q to be registered for enabled auth", modelID)
	}

	// 2. Disable openai-compatibility auth: must stay in manager as disabled, unregister models, and not be routable.
	disabledCfg := &config.Config{
		OpenAICompatibility: []config.OpenAICompatibility{
			{
				Name:     "compat-test",
				BaseURL:  "https://compat.example.com/v1",
				Disabled: true,
				Models: []config.OpenAICompatibilityModel{
					{Name: modelID},
				},
				APIKeyEntries: []config.OpenAICompatibilityAPIKey{
					{APIKey: "sk-compat-test"},
				},
			},
		},
	}
	svc.cfg = disabledCfg
	svc.registerConfigAPIKeyAuths(ctx, disabledCfg)

	got, ok := manager.GetByID(authID)
	if !ok || got == nil {
		t.Fatalf("expected disabled auth %s to remain in manager", authID)
	}
	if !got.Disabled || got.Status != coreauth.StatusDisabled {
		t.Fatalf("expected disabled auth, got disabled=%v status=%s", got.Disabled, got.Status)
	}
	if GlobalModelRegistry().ClientSupportsModel(authID, modelID) || len(GlobalModelRegistry().GetModelsForClient(authID)) != 0 {
		t.Fatalf("expected model %q to be unregistered when disabled, got models=%v", modelID, GlobalModelRegistry().GetModelsForClient(authID))
	}
	if avail := manager.AvailableProviders(); len(avail) != 0 {
		t.Fatalf("expected no available providers when disabled, got %v", avail)
	}

	// 3. Re-enable openai-compatibility auth: models must be re-registered.
	svc.cfg = cfg
	svc.registerConfigAPIKeyAuths(ctx, cfg)
	got, ok = manager.GetByID(authID)
	if !ok || got == nil || got.Disabled || got.Status != coreauth.StatusActive {
		t.Fatalf("expected re-enabled active auth, got %+v", got)
	}
	if !GlobalModelRegistry().ClientSupportsModel(authID, modelID) {
		t.Fatalf("expected model %q to be re-registered after re-enable", modelID)
	}

	// 4. Delete openai-compatibility entry from config: auth must be removed and models unregistered.
	emptyCfg := &config.Config{}
	svc.cfg = emptyCfg
	svc.registerConfigAPIKeyAuths(ctx, emptyCfg)
	if _, ok := manager.GetByID(authID); ok {
		t.Fatalf("expected deleted auth %s to be removed from manager", authID)
	}
	if GlobalModelRegistry().ClientSupportsModel(authID, modelID) || len(GlobalModelRegistry().GetModelsForClient(authID)) != 0 {
		t.Fatalf("expected model %q to be unregistered after deletion, got models=%v", modelID, GlobalModelRegistry().GetModelsForClient(authID))
	}
}

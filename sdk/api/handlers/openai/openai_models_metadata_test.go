package openai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestOpenAIModels_ExposesMetadataAndOmitsZeroValues(t *testing.T) {
	gin.SetMode(gin.TestMode)

	clientID := "test-openai-models-metadata"
	reg := registry.GetGlobalRegistry()
	reg.RegisterClient(clientID, "openai", []*registry.ModelInfo{
		{
			ID:                        "full-meta-model",
			Object:                    "model",
			Created:                   1700000001,
			OwnedBy:                   "anthropic",
			ContextLength:             200000,
			MaxCompletionTokens:       64000,
			SupportedInputModalities:  []string{"text", "image"},
			SupportedOutputModalities: []string{"text"},
			Thinking: &registry.ThinkingSupport{
				Levels: []string{"low", "medium", "high", "xhigh"},
			},
		},
		{
			ID:                  "override-ctx-and-budget-thinking",
			Object:              "model",
			OwnedBy:             "google",
			ContextLength:       128000,
			MaxContextLength:    1048576,
			MaxCompletionTokens: 65536,
			Thinking: &registry.ThinkingSupport{
				Min:            1024,
				Max:            32768,
				DynamicAllowed: true,
			},
		},
		{
			ID:      "minimal-model",
			Object:  "model",
			OwnedBy: "custom",
		},
	})
	t.Cleanup(func() {
		reg.UnregisterClient(clientID)
	})

	h := NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, nil))
	rr := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rr)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)

	h.OpenAIModels(c)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Object string           `json:"object"`
		Data   []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if payload.Object != "list" {
		t.Fatalf("object = %q, want list", payload.Object)
	}

	byID := make(map[string]map[string]any, len(payload.Data))
	for _, item := range payload.Data {
		if id, ok := item["id"].(string); ok {
			byID[id] = item
		}
	}

	full := byID["full-meta-model"]
	if full == nil {
		t.Fatalf("missing full-meta-model in response: %v", payload.Data)
	}
	if full["object"] != "model" || full["owned_by"] != "anthropic" || full["created"] != float64(1700000001) {
		t.Fatalf("core fields mismatch: %+v", full)
	}
	if full["context_length"] != float64(200000) {
		t.Fatalf("context_length = %v, want 200000", full["context_length"])
	}
	if full["max_output_tokens"] != float64(64000) {
		t.Fatalf("max_output_tokens = %v, want 64000", full["max_output_tokens"])
	}
	if !reflect.DeepEqual(full["input_modalities"], []any{"text", "image"}) {
		t.Fatalf("input_modalities = %#v, want [text image]", full["input_modalities"])
	}
	if !reflect.DeepEqual(full["output_modalities"], []any{"text"}) {
		t.Fatalf("output_modalities = %#v, want [text]", full["output_modalities"])
	}
	if !reflect.DeepEqual(full["supported_reasoning_levels"], []any{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("supported_reasoning_levels = %#v, want [low medium high xhigh]", full["supported_reasoning_levels"])
	}
	if _, exists := full["reasoning"]; exists {
		t.Fatalf("unexpected reasoning bool when supported_reasoning_levels is present: %+v", full)
	}

	override := byID["override-ctx-and-budget-thinking"]
	if override == nil {
		t.Fatalf("missing override-ctx-and-budget-thinking in response")
	}
	if override["context_length"] != float64(1048576) {
		t.Fatalf("context_length = %v, want 1048576 (MaxContextLength override)", override["context_length"])
	}
	if override["max_output_tokens"] != float64(65536) {
		t.Fatalf("max_output_tokens = %v, want 65536", override["max_output_tokens"])
	}
	if override["reasoning"] != true {
		t.Fatalf("reasoning = %v, want true for budget-based thinking", override["reasoning"])
	}
	if _, exists := override["supported_reasoning_levels"]; exists {
		t.Fatalf("unexpected supported_reasoning_levels for budget-based thinking: %+v", override)
	}

	minimal := byID["minimal-model"]
	if minimal == nil {
		t.Fatalf("missing minimal-model in response")
	}
	if minimal["id"] != "minimal-model" || minimal["object"] != "model" || minimal["owned_by"] != "custom" {
		t.Fatalf("minimal core fields mismatch: %+v", minimal)
	}
	for _, omitted := range []string{
		"created",
		"context_length",
		"max_output_tokens",
		"input_modalities",
		"output_modalities",
		"supported_reasoning_levels",
		"reasoning",
	} {
		if _, exists := minimal[omitted]; exists {
			t.Errorf("minimal-model unexpectedly emitted %q: %+v", omitted, minimal)
		}
	}
}

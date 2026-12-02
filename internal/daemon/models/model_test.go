package models_test

import (
	"testing"

	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/warp"
)

func TestModelSupportsInputModality(t *testing.T) {
	unknown := models.Model{}
	for _, mod := range []string{"text", "image", "pdf", "audio"} {
		if !unknown.SupportsInputModality(mod) {
			t.Fatalf("unknown Modalities.Input should default to supported for %q", mod)
		}
	}

	vision := models.Model{Modalities: models.Modalities{Input: []string{"text", "image", "pdf"}}}
	if !vision.SupportsInputModality("image") || !vision.SupportsInputModality("pdf") {
		t.Fatal("expected image and pdf to be supported")
	}

	if vision.SupportsInputModality("audio") {
		t.Fatal("expected audio not to be supported")
	}

	textOnly := models.Model{Modalities: models.Modalities{Input: []string{"text"}}}
	if textOnly.SupportsInputModality("image") {
		t.Fatal("expected image not to be supported on text-only model")
	}
}

func TestCatalogModelProjection(t *testing.T) {
	m := models.Merge("provider/model", "openai", &warp.ProviderModel{
		ID:           "model",
		Label:        "Friendly",
		Limits:       warp.ProviderModelLimits{Context: 5000},
		Capabilities: &warp.ProviderModelCapabilities{Tools: new(false)},
		Cost: &warp.ProviderModelCost{
			Input: 3,
			Tiers: []warp.ProviderModelCostTier{
				{
					Label: "large",
					Tier:  warp.ProviderModelCostTierCondition{Type: "context", Size: 100},
					Input: 5,
				},
			},
		},
	}, &profile.Profile{
		Name:         "Built-in",
		Limits:       profile.Limits{Context: 9000, Output: 700},
		Capabilities: profile.Capabilities{ToolCall: true},
		Pricing:      profile.Pricing{Input: 1, Output: 2},
	})

	got := m.ToAPI()
	if got.Label != "Friendly" || got.ContextLimit != 5000 || got.OutputLimit != 700 ||
		got.Capabilities.Tools == nil || *got.Capabilities.Tools {
		t.Fatalf("unexpected effective model: %+v", got)
	}

	if got.Pricing == nil || got.Pricing.Input != 3 || got.Pricing.Output != 0 ||
		len(got.Pricing.Tiers) != 1 || got.Pricing.Tiers[0].ConditionSize != 100 {
		t.Fatalf("unexpected pricing: %+v", got.Pricing)
	}
}

func TestThinkingDescriptions(t *testing.T) {
	values := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "auto", "custom", "HIGH"}

	got := models.ToAPIThinkingValues("effort", values)
	for i, value := range values {
		if got[i].Value != value {
			t.Fatalf("value %d changed: %+v", i, got[i])
		}

		if (got[i].Description == "") != (value == "custom") {
			t.Fatalf("unexpected description for %q: %q", value, got[i].Description)
		}
	}

	if other := models.ToAPIThinkingValues("toggle", []string{"high"}); other[0].Description != "" {
		t.Fatalf("non-effort value received a hint: %+v", other)
	}

	model := models.Merge("test/model", "test", &warp.ProviderModel{
		ID: "model",
		Capabilities: &warp.ProviderModelCapabilities{
			Thinking: []warp.ProviderModelThinkingCapability{
				{Type: "effort", AllowedEfforts: values},
			},
		},
	}, nil).ToAPI()
	if len(model.Thinking) != 1 || len(model.Thinking[0].Values) != len(values) ||
		model.Thinking[0].Values[2].Description == "" {
		t.Fatalf("workspace model missing descriptions: %+v", model.Thinking)
	}

	model = models.Merge("test/model", "test", nil, &profile.Profile{
		Capabilities: profile.Capabilities{
			ReasoningOptions: []profile.ReasoningOption{
				{Type: "effort", Values: values},
			},
		},
	}).ToAPI()
	if len(model.Thinking) != 1 || len(model.Thinking[0].Values) != len(values) ||
		model.Thinking[0].Values[2].Description == "" || model.Thinking[0].Values[8].Description != "" {
		t.Fatalf("profile model has incorrect descriptions: %+v", model.Thinking)
	}
}

func TestToAPIModelWithSlashInID(t *testing.T) {
	pm := warp.ProviderModel{
		ID:    "ddalcu/Qwen3.8-27B-MLX-Serve-4bit",
		Name:  "qwen3.8-27b-mlx-serve-4bit",
		Label: "Qwen 3.8 (MLX Serve)",
		Limits: warp.ProviderModelLimits{
			Context: 262144,
			Output:  32768,
		},
	}

	got := models.Merge("mlx-serve/"+models.ID(pm.ID), "openai", &pm, nil).ToAPI()
	if got.ID != "mlx-serve/ddalcu/Qwen3.8-27B-MLX-Serve-4bit" {
		t.Errorf("got.ID = %q, want %q", got.ID, "mlx-serve/ddalcu/Qwen3.8-27B-MLX-Serve-4bit")
	}

	if got.Provider != "mlx-serve" {
		t.Errorf("got.Provider = %q, want %q", got.Provider, "mlx-serve")
	}

	if got.Label != "Qwen 3.8 (MLX Serve)" {
		t.Errorf("got.Label = %q, want %q", got.Label, "Qwen 3.8 (MLX Serve)")
	}
}

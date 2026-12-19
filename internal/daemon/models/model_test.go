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

func TestMergeProfileWithUnknownCapabilities(t *testing.T) {
	metadataOnly := &profile.Profile{
		ID:          "future-model",
		Name:        "Future Model",
		Description: "Discovered without static capability metadata",
		Limits:      profile.Limits{Context: 1050000},
		Modalities: profile.Modalities{
			Inputs:  []profile.Modality{},
			Outputs: []profile.Modality{},
		},
	}

	if models.HasKnownCapabilities(*metadataOnly) {
		t.Fatal("metadata-only profile must not report known capabilities")
	}

	got := models.Merge("codex/future-model", "codex", &warp.ProviderModel{
		ID:    "future-model",
		Name:  "future-model",
		Label: "Future Model",
	}, metadataOnly)

	if got.Name != "Future Model" || got.Description != metadataOnly.Description || got.Limits.Context != 1050000 {
		t.Fatalf("metadata-only profile lost scalar metadata: %+v", got)
	}

	if got.Capabilities.Completion != nil ||
		got.Capabilities.Decision != nil ||
		got.Capabilities.Embedding != nil ||
		got.Capabilities.Tools != nil ||
		got.Capabilities.Attachment != nil ||
		got.Capabilities.Temperature != nil {
		t.Fatalf("metadata-only profile should leave capabilities nil, got %+v", got.Capabilities)
	}

	if !got.SupportsCompletion() {
		t.Fatal("metadata-only profile should default to supporting completion")
	}

	if !got.SupportsInputModality("text") {
		t.Fatal("metadata-only profile with empty modalities should default to supporting text input")
	}

	embedOnly := &profile.Profile{
		ID:           "embed-only",
		Name:         "Embed Only",
		Capabilities: profile.Capabilities{Embedding: true},
	}

	if !models.HasKnownCapabilities(*embedOnly) {
		t.Fatal("embedding-only profile must report known capabilities")
	}

	embed := models.Merge("openai/embed-only", "openai", nil, embedOnly)
	if embed.Capabilities.Completion == nil || *embed.Capabilities.Completion {
		t.Fatalf("embedding-only profile should mark completion false, got %+v", embed.Capabilities.Completion)
	}

	if embed.SupportsCompletion() {
		t.Fatal("embedding-only profile must not support completion")
	}

	if !embed.Capabilities.SupportsEmbedding() {
		t.Fatal("embedding-only profile should support embedding")
	}
}

func TestModelSupportsOutputModality(t *testing.T) {
	unknown := models.Model{}
	for _, mod := range []string{"text", "image", "audio", "video"} {
		if !unknown.SupportsOutputModality(mod) {
			t.Fatalf("unknown Modalities.Output should default to supported for %q", mod)
		}
	}

	if unknown.HasOutputModalities() {
		t.Fatal("unknown model should not report declared output modalities")
	}

	textOnly := models.Model{Modalities: models.Modalities{Output: []string{"text"}}}
	if !textOnly.HasOutputModalities() {
		t.Fatal("text-only model should report declared output modalities")
	}

	if !textOnly.SupportsOutputModality("text") || !textOnly.SupportsOutputModality("") {
		t.Fatal("text-only model should support text output and empty modality")
	}

	if textOnly.SupportsOutputModality("image") || textOnly.SupportsOutputModality("audio") {
		t.Fatal("text-only model must not support image or audio output")
	}

	multi := models.Model{Modalities: models.Modalities{Output: []string{"text", "image"}}}
	if !multi.SupportsOutputModality("image") || multi.SupportsOutputModality("video") {
		t.Fatal("multimodal output model should support image but not video")
	}
}

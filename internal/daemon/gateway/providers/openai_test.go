package providers

import (
	"testing"

	loomopenai "github.com/masterkeysrd/loom/providers/openai"
)

func TestOpenAIProviderOptions(t *testing.T) {
	for _, tc := range []struct {
		config map[string]any
		mode   loomopenai.APIMode
		limit  int64
	}{
		{
			config: map[string]any{
				"responsesAPI": true,
				"fileSearch":   map[string]any{"maxNumResults": 20},
			},
			mode:  loomopenai.APIModeResponses,
			limit: 20,
		},
		{
			config: map[string]any{
				"responses_api": false,
				"file_search":   map[string]any{"max_num_results": 5},
			},
			mode:  loomopenai.APIModeChatCompletions,
			limit: 5,
		},
	} {
		opts, err := parseOpenAIConfig("test", tc.config)
		if err != nil {
			t.Fatal(err)
		}

		var cfg loomopenai.Config

		for _, opt := range opts {
			opt(&cfg)
		}

		if cfg.APIMode != tc.mode || cfg.Responses.FileSearch.MaxNumResults != tc.limit {
			t.Fatalf("unexpected mode or file search limit: %s, %+v", cfg.APIMode, cfg.Responses.FileSearch)
		}
	}
}

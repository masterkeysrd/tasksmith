package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	loomollama "github.com/masterkeysrd/loom/providers/ollama"
	"github.com/ollama/ollama/api"
)

func openOllama(ctx context.Context, cfg Spec) (*Instance, error) {
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = defaultOllamaEndpoint
	}

	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ollama endpoint %q: %w", ErrInvalidConfig, endpoint, err)
	}

	inst := &Instance{}

	httpClient, _ := inst.httpClient(cfg, []string{"Authorization"})
	if inst.AuthErr != nil {
		return inst, nil
	}
	client := api.NewClient(u, httpClient)
	ollamaProv := (&loomollama.Provider{}).NewProvider(client, u)
	inst.LLM = ollamaProv
	inst.Decision = ollamaProv
	inst.Embedding = ollamaProv

	return inst, nil
}

const defaultOllamaEndpoint = "http://127.0.0.1:11434"

func ProbeOllama(ctx context.Context, endpoint string) error {
	if endpoint == "" {
		endpoint = defaultOllamaEndpoint
	}

	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("invalid Ollama endpoint")
	}
	u.RawQuery, u.Fragment, u.ForceQuery = "", "", false

	probe, err := http.NewRequestWithContext(ctx, http.MethodGet, u.JoinPath("/api/tags").String(), nil)
	if err != nil {
		return errors.New("invalid Ollama request")
	}

	client := &http.Client{
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	resp, err := client.Do(probe)
	if err != nil {
		return fmt.Errorf("failed to reach Ollama at %s: %v", endpoint, err)
	}

	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("Ollama probe returned " + resp.Status)
	}

	return nil
}

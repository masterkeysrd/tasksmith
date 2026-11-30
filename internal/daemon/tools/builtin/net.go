package builtin

import (
	"context"
	"fmt"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
)

type webFetchTool struct {
	std *std.Std
}

func (t *webFetchTool) Prepare(ctx context.Context, in api.WebFetchInput) (*tools.Plan, error) {
	res, err := t.std.Fetch(ctx, std.FetchRequest{
		URL:    in.URL,
		Format: in.Format,
		DryRun: true,
	})
	if err != nil {
		return nil, err
	}

	return &tools.Plan{
		ToolName: ToolWebFetch,
		Action:   api.ActionNet,
		Safety:   api.SafetyUnknown,
		Target:   res.URL,
		Summary:  fmt.Sprintf("Fetch URL: %s", res.URL),
		ReadOnly: true,
	}, nil
}

func (t *webFetchTool) Execute(ctx context.Context, in api.WebFetchInput) (api.WebFetchOutput, error) {
	res, err := t.std.Fetch(ctx, std.FetchRequest{
		URL:     in.URL,
		Headers: in.Headers,
		Format:  in.Format,
	})
	if err != nil {
		return api.WebFetchOutput{}, err
	}

	text := tools.Spill(ctx, res.Text)
	if res.Truncated {
		text += "\n\nThe remote response body was truncated at the fetch limit. The omitted bytes cannot " +
			"be recovered from the spill file."
	}

	return api.WebFetchOutput{
		URL:         res.URL,
		StatusCode:  res.StatusCode,
		ContentType: res.ContentType,
		Text:        text,
	}, nil
}

type downloadTool struct {
	std   *std.Std
	guard *shellguard.Guard
}

func (t *downloadTool) Prepare(ctx context.Context, in api.DownloadInput) (*tools.Plan, error) {
	res, err := t.std.Download(ctx, std.DownloadRequest{
		URL:      in.URL,
		Path:     in.Path,
		Headers:  in.Headers,
		Force:    in.Force,
		MaxBytes: in.MaxBytes,
		DryRun:   true,
	})
	if err != nil {
		return nil, err
	}

	safety := api.SafetyUnknown
	if _, evalSafety := t.guard.EvaluatePath(res.Path, api.ActionWrite); evalSafety == api.SafetyUnsafe {
		safety = api.SafetyUnsafe
	}

	return withPathPosture(t.guard, &tools.Plan{
		ToolName: ToolDownload,
		Action:   api.ActionWrite,
		Safety:   safety,
		Target:   res.Path,
		Paths:    []string{res.Path},
		Summary:  fmt.Sprintf("Download file: %s", res.Path),
		ReadOnly: false,
	}, res.Path), nil
}

func (t *downloadTool) Execute(ctx context.Context, in api.DownloadInput) (api.DownloadOutput, error) {
	var timeout time.Duration
	if in.TimeoutMs > 0 {
		timeout = time.Duration(in.TimeoutMs) * time.Millisecond
	}

	res, err := t.std.Download(ctx, std.DownloadRequest{
		URL:      in.URL,
		Path:     in.Path,
		Headers:  in.Headers,
		Force:    in.Force,
		Timeout:  timeout,
		MaxBytes: in.MaxBytes,
		DryRun:   false,
	})
	if err != nil {
		return api.DownloadOutput{}, err
	}

	return api.DownloadOutput{
		URL:          res.URL,
		Path:         res.Path,
		StatusCode:   res.StatusCode,
		ContentType:  res.ContentType,
		BytesWritten: res.BytesWritten,
		Created:      res.Created,
		BeforeHash:   res.BeforeHash,
		AfterHash:    res.AfterHash,
		IsBinary:     res.IsBinary,
	}, nil
}

// webSearchTool runs a web search from the daemon host through std.Search. It
// is annotated isReadOnly + isOpenWorld: the query mutates nothing, but the
// permission pipeline still gates every open-world lookup per mode.
type webSearchTool struct {
	std *std.Std
}

func (t *webSearchTool) Prepare(ctx context.Context, in api.WebSearchInput) (*tools.Plan, error) {
	res, err := t.std.Search(ctx, std.SearchRequest{
		Query:  in.Query,
		Limit:  in.Limit,
		DryRun: true,
	})
	if err != nil {
		return nil, err
	}

	return &tools.Plan{
		ToolName: ToolWebSearch,
		Action:   api.ActionNet,
		Safety:   api.SafetyUnknown,
		Target:   res.Query,
		Summary:  fmt.Sprintf("Search the web: %s", res.Query),
		ReadOnly: true,
	}, nil
}

func (t *webSearchTool) Execute(ctx context.Context, in api.WebSearchInput) (api.WebSearchOutput, error) {
	res, err := t.std.Search(ctx, std.SearchRequest{
		Query:          in.Query,
		AllowedDomains: in.AllowedDomains,
		BlockedDomains: in.BlockedDomains,
		Limit:          in.Limit,
	})
	if err != nil {
		return api.WebSearchOutput{}, err
	}

	results := make([]api.WebSearchResult, 0, len(res.Hits))
	for _, hit := range res.Hits {
		results = append(results, api.WebSearchResult{
			Title:   hit.Title,
			URL:     hit.URL,
			Snippet: hit.Snippet,
		})
	}

	return api.WebSearchOutput{
		Query:     res.Query,
		Results:   results,
		Truncated: res.Truncated,
	}, nil
}

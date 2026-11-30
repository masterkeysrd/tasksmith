package metrics

import (
	"context"
	"strconv"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
)

// LLMCall describes one LLM request for [RecordLLMCall].
type LLMCall struct {
	Provider  string
	Model     string
	Purpose   Purpose
	Status    Status
	ErrorKind string

	Tokens   api.UsageTokens
	Cost     Cost   // nano-USD
	CostTier string // empty = base pricing
	Priced   bool
	// Billing is [BillingQuota] for subscription-billed calls and
	// [BillingToken] (or empty) otherwise.
	Billing string

	Duration   time.Duration
	TTFT       time.Duration
	Processing time.Duration
	Generation time.Duration
}

// Cost is the nano-USD cost breakdown of an LLM call.
type Cost struct{ Input, Output, CacheRead, CacheWrite, Reasoning, Total int64 }

// ToolCall describes one tool execution for [RecordToolCall].
type ToolCall struct {
	Tool       string
	ToolCallID string
	Status     Status
	ErrorKind  string
	Duration   time.Duration
}

// RecordLLMCall records an llm_call. A nil recorder disables recording.
func RecordLLMCall(ctx context.Context, r Recorder, c LLMCall) error {
	if r == nil {
		return nil
	}
	rec := Record{
		Kind:   api.KindLLMCall,
		Status: c.Status,
		Attrs: attrs(
			api.AttrProvider, c.Provider,
			api.AttrModel, c.Model,
			api.AttrPurpose, string(c.Purpose),
			api.AttrCostTier, c.CostTier,
			api.AttrPriced, strconv.FormatBool(c.Priced),
			api.AttrBilling, c.Billing,
			api.AttrErrorKind, c.ErrorKind,
		),
	}
	add := func(m Metric, v int64) {
		if v != 0 {
			rec.Measurements = append(rec.Measurements, Measurement{Metric: m, Value: v})
		}
	}
	add(api.TokensInput, c.Tokens.Input)
	add(api.TokensOutput, c.Tokens.Output)
	add(api.TokensCacheRead, c.Tokens.CacheRead)
	add(api.TokensCacheWrite, c.Tokens.CacheWrite)
	add(api.TokensReasoning, c.Tokens.Reasoning)
	add(api.CostInput, c.Cost.Input)
	add(api.CostOutput, c.Cost.Output)
	add(api.CostCacheRead, c.Cost.CacheRead)
	add(api.CostCacheWrite, c.Cost.CacheWrite)
	add(api.CostReasoning, c.Cost.Reasoning)
	add(api.CostTotal, c.Cost.Total)
	rec.Measurements = append(
		rec.Measurements,
		Measurement{Metric: api.LatencyDuration, Value: c.Duration.Milliseconds()},
	)
	add(api.LatencyTTFT, c.TTFT.Milliseconds())
	add(api.LatencyProcessing, c.Processing.Milliseconds())
	add(api.LatencyGeneration, c.Generation.Milliseconds())

	return r.Record(ctx, rec)
}

// RecordToolCall records a tool_call. A nil recorder disables recording.
func RecordToolCall(ctx context.Context, r Recorder, c ToolCall) error {
	if r == nil {
		return nil
	}

	return r.Record(ctx, Record{
		Kind:   api.KindToolCall,
		Status: c.Status,
		Attrs: attrs(
			api.AttrTool, c.Tool,
			api.AttrToolCallID, c.ToolCallID,
			api.AttrErrorKind, c.ErrorKind,
		),
		Measurements: []Measurement{{Metric: api.LatencyDuration, Value: c.Duration.Milliseconds()}},
	})
}

// attrs builds attrs from key/value pairs, omitting empty values.
func attrs(kv ...string) []Attr {
	out := make([]Attr, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			out = append(out, Attr{Key: kv[i], Value: kv[i+1]})
		}
	}

	return out
}

// RecordFileChange records a file_change. A nil recorder disables recording.
func RecordFileChange(ctx context.Context, r Recorder, c api.FileChange) error {
	if r == nil {
		return nil
	}

	revert := ""
	if c.Tool == "revert" {
		revert = "true"
	}

	rec := Record{
		Kind:   api.KindFileChange,
		Status: StatusOK,
		Attrs: attrs(
			api.AttrTool, c.Tool,
			api.AttrToolCallID, c.ToolCallID,
			api.AttrPath, c.Path,
			api.AttrSource, string(c.Source),
			api.AttrChange, string(c.Kind),
			api.AttrRevert, revert,
		),
		Measurements: []Measurement{{Metric: api.FilesChanged, Value: 1}},
	}
	if c.Additions != 0 {
		rec.Measurements = append(rec.Measurements, Measurement{Metric: api.LinesAdded, Value: int64(c.Additions)})
	}

	if c.Deletions != 0 {
		rec.Measurements = append(rec.Measurements, Measurement{Metric: api.LinesRemoved, Value: int64(c.Deletions)})
	}

	return r.Record(ctx, rec)
}

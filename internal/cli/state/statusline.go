package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
)

type StatusLineSegmentID string

const (
	StatusLineHint     StatusLineSegmentID = "hint"
	StatusLineMode     StatusLineSegmentID = "mode"
	StatusLineModel    StatusLineSegmentID = "model"
	StatusLineEffort   StatusLineSegmentID = "effort"
	StatusLineWarnings StatusLineSegmentID = "warnings"
	StatusLineContext  StatusLineSegmentID = "context"
	StatusLineCost     StatusLineSegmentID = "cost"
	StatusLineTokens   StatusLineSegmentID = "tokens"
)

var DefaultStatusLineRows = defaultStatusLineRows()

func defaultStatusLineRows() [][]StatusLineSegmentID {
	return [][]StatusLineSegmentID{
		{StatusLineHint, StatusLineMode, StatusLineModel, StatusLineEffort, StatusLineWarnings},
		{StatusLineContext, StatusLineCost, StatusLineTokens},
	}
}

type StatusLineConfig struct {
	Rows    [][]StatusLineSegmentID `json:"rows"`
	Compact bool                    `json:"compact"`
}

type StatusLineState struct {
	cfg     StatusLineConfig
	dropped []string
}

func defaultStatusLine(compact bool) StatusLineConfig {
	return StatusLineConfig{
		Rows:    defaultStatusLineRows(),
		Compact: compact,
	}
}

func statusLineConfigPath() (string, error) {
	return xdg.SubConfigDir("statusline.json")
}

func ValidateStatusLineConfig(cfg StatusLineConfig) (StatusLineConfig, []string) {
	cleaned := StatusLineConfig{Rows: [][]StatusLineSegmentID{{}, {}}, Compact: cfg.Compact}
	defaults := defaultStatusLineRows()
	seen := make(map[StatusLineSegmentID]bool)
	var dropped []string

	for i, row := range cfg.Rows {
		if i >= len(cleaned.Rows) {
			dropped = append(dropped, fmt.Sprintf("row %d exceeds the two-row limit", i+1))
			continue
		}

		for _, raw := range row {
			id := StatusLineSegmentID(strings.ToLower(strings.TrimSpace(string(raw))))
			switch {
			case id == "":
			case !slices.Contains(defaults[0], id) && !slices.Contains(defaults[1], id):
				dropped = append(dropped, string(id))
			case seen[id]:
				dropped = append(dropped, fmt.Sprintf("duplicate segment %q", id))
			default:
				seen[id] = true
				cleaned.Rows[i] = append(cleaned.Rows[i], id)
			}
		}
	}

	if len(seen) == 0 {
		return defaultStatusLine(cfg.Compact), dropped
	}

	return cleaned, dropped
}

func (s *Stores) LoadStatusLine() {
	path, err := statusLineConfigPath()
	if err != nil {
		return
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return
	}

	var raw StatusLineConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		s.StatusLine.Update(func(state *StatusLineState) {
			state.dropped = []string{fmt.Sprintf("statusline.json: %v", err)}
		})

		return
	}
	_, _ = s.ApplyStatusLine(raw)
}

func (s *Stores) ApplyStatusLine(cfg StatusLineConfig) ([]string, error) {
	cleaned, dropped := ValidateStatusLineConfig(cfg)
	s.StatusLine.Update(kites.Bind((*StatusLineState).apply, StatusLineState{cfg: cleaned, dropped: dropped}))

	return dropped, nil
}

func (s *Stores) SaveStatusLine(cfg StatusLineConfig) ([]string, error) {
	cleaned, dropped := ValidateStatusLineConfig(cfg)

	path, err := statusLineConfigPath()
	if err != nil {
		return dropped, err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return dropped, err
	}

	data, err := json.MarshalIndent(cleaned, "", "  ")
	if err != nil {
		return dropped, err
	}

	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return dropped, err
	}
	s.StatusLine.Update(kites.Bind((*StatusLineState).apply, StatusLineState{cfg: cleaned, dropped: dropped}))

	return dropped, nil
}

func (s *Stores) GetStatusLine() StatusLineConfig {
	return s.StatusLine.Get().cfg
}

func (s *Stores) GetStatusLineDropped() []string {
	return s.StatusLine.Get().dropped
}

func UseStatusLine() StatusLineConfig {
	return kites.UseContext(StatusLineCtx, func(s StatusLineState) StatusLineConfig { return s.cfg })
}

func (state *StatusLineState) apply(next StatusLineState) {
	*state = next
}

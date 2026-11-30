package store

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

type statusLineState struct {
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

func (s *Store) LoadStatusLine() {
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
		s.statusLine.Set(func(state statusLineState) statusLineState {
			state.dropped = []string{fmt.Sprintf("statusline.json: %v", err)}
			return state
		})

		return
	}
	_, _ = s.ApplyStatusLine(raw)
}

func (s *Store) ApplyStatusLine(cfg StatusLineConfig) ([]string, error) {
	cleaned, dropped := ValidateStatusLineConfig(cfg)
	s.statusLine.Set(func(statusLineState) statusLineState {
		return statusLineState{cfg: cleaned, dropped: dropped}
	})

	return dropped, nil
}

func (s *Store) SaveStatusLine(cfg StatusLineConfig) ([]string, error) {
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
	s.statusLine.Set(func(statusLineState) statusLineState {
		return statusLineState{cfg: cleaned, dropped: dropped}
	})

	return dropped, nil
}

func (s *Store) GetStatusLine() StatusLineConfig {
	return s.statusLine.Get().cfg
}

func (s *Store) GetStatusLineDropped() []string {
	return s.statusLine.Get().dropped
}

func UseStatusLine() StatusLineConfig {
	s := Use()
	return kites.Use(s.statusLine, func(s statusLineState) StatusLineConfig { return s.cfg })
}

func LoadStatusLine() { defaultStore.LoadStatusLine() }

func ApplyStatusLine(cfg StatusLineConfig) ([]string, error) {
	return defaultStore.ApplyStatusLine(cfg)
}

func SaveStatusLine(cfg StatusLineConfig) ([]string, error) { return defaultStore.SaveStatusLine(cfg) }

func GetStatusLine() StatusLineConfig { return defaultStore.GetStatusLine() }

func GetStatusLineDropped() []string { return defaultStore.GetStatusLineDropped() }

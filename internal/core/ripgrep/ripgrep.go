package ripgrep

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"

	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
)

// ErrNotAvailable is returned when the ripgrep binary cannot be found or executed.
var ErrNotAvailable = errors.New("ripgrep: rg binary not available")

// ExecFunc executes a binary by name with args in dir and streams its output to stdout.
type ExecFunc func(
	ctx context.Context,
	name string,
	args []string,
	dir string,
	stdout io.Writer,
) (exitCode int, err error)

// Runner executes ripgrep commands through an injected ExecFunc (such as a
// sandbox Proc capability) and caches binary availability per Runner instance.
type Runner struct {
	exec        ExecFunc
	mu          sync.Mutex
	available   bool
	lastChecked time.Time
}

// New creates a new ripgrep Runner backed by execFn.
func New(execFn ExecFunc) *Runner {
	return &Runner{exec: execFn}
}

// IsAvailable reports whether the ripgrep (rg) binary is available via Runner's ExecFunc.
// If rg was not found previously, it re-checks at most once every 30 seconds.
func (r *Runner) IsAvailable(ctx context.Context) bool {
	if r == nil || r.exec == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.available {
		return true
	}

	now := time.Now()
	if !r.lastChecked.IsZero() && now.Sub(r.lastChecked) < 30*time.Second {
		return false
	}
	r.lastChecked = now
	exitCode, err := r.exec(ctx, "rg", []string{"--version"}, ".", io.Discard)
	r.available = (err == nil && exitCode == 0)

	return r.available
}

// GlobOptions configures file matching options for [Glob].
type GlobOptions struct {
	IncludeHidden bool
	Ignore        []string
}

// Glob searches for files matching pattern under searchPath using ripgrep.
func (r *Runner) Glob(ctx context.Context, searchPath, pattern string, opts ...GlobOptions) ([]string, error) {
	if !r.IsAvailable(ctx) {
		return nil, ErrNotAvailable
	}

	var opt GlobOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	args := []string{"--files", "--null", "--glob", "!.git", "--glob", "!.bare"}
	if opt.IncludeHidden {
		args = append(args, "--hidden")
	}

	for _, ig := range opt.Ignore {
		ig = strings.TrimPrefix(strings.TrimSpace(ig), "./")
		if ig == "" {
			continue
		}

		args = append(args, "--glob", "!"+ig)
		if !strings.HasSuffix(ig, "/**") && !strings.HasSuffix(ig, "/*") {
			args = append(args, "--glob", "!"+strings.TrimSuffix(ig, "/")+"/**")
		}
	}

	if pattern != "" {
		args = append(args, "--glob", pattern)
		if !strings.HasSuffix(pattern, "/*") && !strings.HasSuffix(pattern, "**") {
			args = append(args, "--glob", strings.TrimSuffix(pattern, "/")+"/**")
		}
	}

	targetDir := "."
	if searchPath != "" {
		targetDir = searchPath
	}
	args = append(args, "--", targetDir)

	var out bytes.Buffer

	exitCode, err := r.exec(ctx, "rg", args, ".", &out)
	if err != nil {
		return nil, fmt.Errorf("ripgrep glob: %w", err)
	}

	if exitCode == 1 {
		return nil, nil
	}

	if exitCode != 0 {
		return nil, fmt.Errorf("ripgrep glob exited with code %d", exitCode)
	}

	entries := bytes.Split(out.Bytes(), []byte{0})
	var matches []string

	for _, entry := range entries {
		raw := strings.TrimSpace(string(entry))
		if raw == "" {
			continue
		}
		slash := filepath.ToSlash(filepath.Clean(raw))

		slash = strings.TrimPrefix(slash, "./")
		if slash != "" && slash != "." {
			matches = append(matches, slash)
		}
	}

	sort.Strings(matches)

	return matches, nil
}

// Match represents a text match returned by [Search].
type Match struct {
	Path          string `json:"path"`
	Line          int    `json:"line"`
	Column        int    `json:"column"`
	Content       string `json:"content"`
	Before, After []string
}

// SearchOptions configures pattern search options for [Search].
type SearchOptions struct {
	ContextLines    int
	Limit           int
	Literal         bool
	Include         *fsutils.Glob
	CaseInsensitive bool
	IncludeHidden   bool
}

type rgMsg struct {
	Type string `json:"type"`
	Data struct {
		Path struct {
			Text string `json:"text"`
		} `json:"path"`
		Lines struct {
			Text string `json:"text"`
		} `json:"lines"`
		LineNumber int `json:"line_number"`
		Submatches []struct {
			Start int `json:"start"`
			End   int `json:"end"`
		} `json:"submatches"`
	} `json:"data"`
}

// Search searches for pattern in text files under searchPath using ripgrep.
func (r *Runner) Search(ctx context.Context, searchPath, pattern string, opts ...SearchOptions) ([]Match, bool, error) {
	if !r.IsAvailable(ctx) {
		return nil, false, ErrNotAvailable
	}

	var opt SearchOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	args := []string{
		"--sort", "path",
		"--max-filesize", strconv.Itoa(MaxFileBytes),
		"--line-buffered",
		"--line-number",
		"--json",
		"-H",
		"--glob", "!.git",
		"--glob", "!.bare",
	}
	if opt.ContextLines > 0 {
		args = append(args, "-C", strconv.Itoa(opt.ContextLines))
	}

	if typeGlob, ok := safeRipgrepTypeGlob(opt.Include); ok {
		args = append(args, "--type-add", "tsinc:"+typeGlob, "--type", "tsinc")
	}

	if opt.IncludeHidden {
		args = append(args, "--hidden")
	}

	if opt.Literal {
		args = append(args, "--fixed-strings")
	}

	if opt.CaseInsensitive {
		args = append(args, "-i")
	}
	args = append(args, "-e", pattern)

	targetDir := "."
	if searchPath != "" {
		targetDir = searchPath
	}
	args = append(args, "--", targetDir)

	child, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	done := make(chan error, 1)

	go func() {
		code, err := r.exec(child, "rg", args, ".", writer)
		if err == nil && code != 0 && code != 1 {
			err = fmt.Errorf("ripgrep search exited with code %d", code)
		}
		_ = writer.CloseWithError(err)
		done <- err
	}()

	collector := NewCollector(opt.Limit, opt.ContextLines)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), 2*MaxFileBytes)

	var decodeErr error
	for scanner.Scan() {
		var msg rgMsg
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			decodeErr = err
			break
		}

		if msg.Type != "match" && msg.Type != "context" {
			continue
		}

		path := filepath.ToSlash(filepath.Clean(msg.Data.Path.Text))
		if g := opt.Include; g != nil && !g.Match(filepath.Base(path)) &&
			!g.Match(path) && !g.Match(strings.TrimPrefix(path, searchPath+"/")) {
			continue
		}

		col := 0
		if msg.Type == "match" {
			col = 1
			if len(msg.Data.Submatches) > 0 {
				col = msg.Data.Submatches[0].Start + 1
			}
		}

		text := strings.TrimSuffix(msg.Data.Lines.Text, "\n")
		if len(text) != len(msg.Data.Lines.Text) {
			text = strings.TrimSuffix(text, "\r")
		}

		if collector.Line(path, msg.Data.LineNumber, col, text) {
			break
		}
	}

	scanErr := scanner.Err()
	cancel()
	_ = reader.Close()
	execErr := <-done

	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}

	if decodeErr != nil {
		return nil, false, decodeErr
	}

	if errors.Is(scanErr, bufio.ErrTooLong) {
		collector.Truncated = true
	} else if scanErr != nil {
		return nil, false, scanErr
	} else if !collector.Truncated && execErr != nil {
		return nil, false, execErr
	}

	return collector.Matches, collector.Truncated, nil
}

// safeRipgrepTypeGlob extracts a conservative basename glob for ripgrep's
// --type-add / --type flags so excluded files are never opened or JSON-encoded,
// while preserving .gitignore precedence (unlike positive --glob, which
// overrides .gitignore). Patterns whose syntax diverges from ripgrep's type
// globs fall back to Go post-filtering.
func safeRipgrepTypeGlob(g *fsutils.Glob) (string, bool) {
	if g == nil {
		return "", false
	}

	pat := strings.TrimSpace(g.Pattern())
	if pat == "" || strings.HasPrefix(pat, "!") || strings.ContainsAny(pat, "{}\\") {
		return "", false
	}

	pat = strings.TrimPrefix(pat, "./")
	if i := strings.LastIndexByte(pat, '/'); i >= 0 {
		pat = pat[i+1:]
	}

	if pat == "" || pat == "*" || pat == "**" || strings.HasPrefix(pat, "include:") {
		return "", false
	}

	return pat, true
}

const (
	MaxFileBytes   = 10 << 20
	MaxResultBytes = 32 << 10
	MaxLineBytes   = 500
)

type Collector struct {
	Matches                []Match
	Truncated              bool
	limit, context, used   int
	history                []string
	historyBytes, lastLine int
	dropped                int
	path                   string
}

func NewCollector(limit, contextLines int) *Collector {
	if limit <= 0 {
		limit = 100
	}

	return &Collector{limit: limit, context: max(0, contextLines)}
}

func matchBytes(m Match) int {
	size := len(m.Path) + len(m.Content) + 32
	for _, s := range m.Before {
		size += len(s) + 4
	}

	for _, s := range m.After {
		size += len(s) + 4
	}

	return size
}

func (c *Collector) Line(path string, number, column int, raw string) bool {
	if path != c.path || number != c.lastLine+1 {
		if c.Truncated {
			return true
		}
		c.history = nil
		c.historyBytes = 0
		c.dropped = 0
	}

	c.path, c.lastLine = path, number
	if column == 0 && c.context == 0 {
		return c.Truncated
	}

	text, _ := strutils.TruncateLine(raw, MaxLineBytes, "...")
	if c.attachAfter(path, number, text) {
		return true
	}

	if column > 0 && !c.Truncated {
		m := Match{Path: path, Line: number, Column: column, Content: text}
		size := matchBytes(m) + c.historyBytes

		missingBefore := c.dropped > 0 && number-c.dropped <= c.context
		switch {
		case len(c.Matches) == 0 && (size > MaxResultBytes || missingBefore):
			before := c.history
			for size > MaxResultBytes && len(before) > 0 {
				size -= len(before[0]) + 4
				before = before[1:]
			}
			m.Before = slices.Clone(before)
			c.Matches = append(c.Matches, m)
			c.Truncated = true

			return true
		case len(c.Matches) >= c.limit || c.used+size > MaxResultBytes || missingBefore:
			c.Truncated = true
		default:
			m.Before = slices.Clone(c.history)
			c.Matches = append(c.Matches, m)
			c.used += size
		}
	}

	if c.Truncated {
		last := c.Matches[len(c.Matches)-1]
		return last.Path != path || number-last.Line >= c.context
	}

	if c.context > 0 {
		c.history = append(c.history, text)
		c.historyBytes += len(text) + 4
		for len(c.history) > c.context || c.historyBytes > MaxResultBytes {
			c.dropped = number - len(c.history) + 1
			c.historyBytes -= len(c.history[0]) + 4
			c.history[0] = ""
			c.history = c.history[1:]
		}
	}

	return false
}

func (c *Collector) attachAfter(path string, number int, text string) bool {
	size := len(text) + 4
	for i := len(c.Matches) - 1; i >= 0; i-- {
		m := &c.Matches[i]
		if m.Path != path || number-m.Line > c.context {
			break
		}
		m.After = append(m.After, text)
		c.used += size
	}
	for c.used > MaxResultBytes && len(c.Matches) > 1 {
		last := len(c.Matches) - 1
		c.used -= matchBytes(c.Matches[last])
		c.Matches[last] = Match{}
		c.Matches = c.Matches[:last]
		c.Truncated = true
	}

	if c.used > MaxResultBytes {
		m := &c.Matches[0]
		m.After = m.After[:len(m.After)-1]
		c.Truncated = true

		return true
	}

	return false
}

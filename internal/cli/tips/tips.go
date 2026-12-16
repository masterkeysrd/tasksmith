package tips

import (
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

const (
	// IdleCompactThreshold is the idle duration after which short provider
	// prompt caches are expiring or expired and /compact is recommended.
	IdleCompactThreshold = 3 * time.Minute

	// IdleClearThreshold is the idle duration after which extended provider
	// prompt caches have expired and /clear is recommended.
	IdleClearThreshold = 1 * time.Hour

	// StreamingTipDelay hides active-turn tips during quick replies so only
	// longer turns display a tip.
	StreamingTipDelay = 5 * time.Second

	// IdleCompactText is shown when an idle session with history crosses
	// IdleCompactThreshold but has not reached IdleClearThreshold.
	IdleCompactText = "Idle for over 3m — run /compact before your next prompt to avoid re-sending uncached history."

	// IdleClearText is shown when an idle session with history reaches
	// IdleClearThreshold, superseding IdleCompactText.
	IdleClearText = "Idle for over 1h — run /clear to start a fresh context."
)

// Context captures live workspace and session signals used to filter tips.
type Context struct {
	HasAgentsMD       bool
	WarningCount      int
	HasHistory        bool
	UsingIconFallback bool
}

// Tip describes a single interactive CLI hint and its optional eligibility filter.
type Tip struct {
	ID     string
	Text   string
	Filter func(Context) bool
}

// Matches reports whether the tip is eligible for ctx.
func (t Tip) Matches(ctx Context) bool {
	if t.Filter == nil {
		return true
	}

	return t.Filter(ctx)
}

// IdleTip returns the idle-session prompt-cache tip for the elapsed idle
// duration, or an empty string when the session has not been idle long enough.
func IdleTip(idle time.Duration) string {
	switch {
	case idle >= IdleClearThreshold:
		return IdleClearText
	case idle >= IdleCompactThreshold:
		return IdleCompactText
	default:
		return ""
	}
}

// Option configures a Selector constructed by NewSelector.
type Option func(*Selector)

// WithRand injects a deterministic random integer generator returning [0, n).
func WithRand(fn func(int) int) Option {
	return func(s *Selector) {
		if fn != nil {
			s.randIntn = fn
		}
	}
}

// WithCatalog replaces the default tip catalog for a Selector.
func WithCatalog(catalog []Tip) Option {
	return func(s *Selector) {
		s.catalog = slices.Clone(catalog)
	}
}

// Selector chooses context-eligible tips without repeating the previous tip
// consecutively when more than one candidate matches.
type Selector struct {
	mu       sync.Mutex
	catalog  []Tip
	randIntn func(int) int
	lastID   string
}

// NewSelector builds a tip Selector backed by the default catalog and
// math/rand/v2 unless overridden via options.
func NewSelector(opts ...Option) *Selector {
	s := &Selector{
		catalog:  Catalog(),
		randIntn: rand.IntN,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

	return s
}

// Eligible returns all tips in the selector's catalog that match ctx.
func (s *Selector) Eligible(ctx Context) []Tip {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.eligibleLocked(ctx)
}

// Next selects one eligible tip for ctx, avoiding the previously selected tip
// when at least two tips are eligible.
func (s *Selector) Next(ctx Context) (Tip, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	candidates := s.eligibleLocked(ctx)
	if len(candidates) == 0 {
		return Tip{}, false
	}

	pool := candidates
	if len(candidates) > 1 && s.lastID != "" {
		filtered := make([]Tip, 0, len(candidates))
		for _, tip := range candidates {
			if tip.ID != s.lastID {
				filtered = append(filtered, tip)
			}
		}

		if len(filtered) > 0 {
			pool = filtered
		}
	}

	idx := s.randIntn(len(pool))
	if idx < 0 || idx >= len(pool) {
		idx = 0
	}

	chosen := pool[idx]
	s.lastID = chosen.ID

	return chosen, true
}

func (s *Selector) eligibleLocked(ctx Context) []Tip {
	out := make([]Tip, 0, len(s.catalog))
	for _, tip := range s.catalog {
		if tip.Matches(ctx) {
			out = append(out, tip)
		}
	}

	return out
}

// Catalog returns a copy of the built-in CLI tip catalog.
func Catalog() []Tip {
	return slices.Clone(defaultCatalog)
}

var defaultCatalog = []Tip{
	{
		ID:   "review",
		Text: "Run /review [target] for a clean, read-only code review of local changes, branches, commits, or PRs.",
	},
	{
		ID:   "grill-me",
		Text: "Use /grill-me before writing code to stress-test an architecture, design, or implementation plan.",
	},
	{
		ID:   "plan",
		Text: "Use /plan [prompt] to explore and review an implementation plan before editing files.",
	},
	{
		ID:     "init",
		Text:   "No AGENTS.md detected — run /init to inspect your repo and generate project guidance.",
		Filter: func(ctx Context) bool { return !ctx.HasAgentsMD },
	},
	{
		ID:   "compact",
		Text: "Use /compact [focus] to summarize conversation history and reclaim context window space.",
	},
	{
		ID:   "clear",
		Text: "Run /clear to start a fresh draft session when switching to an unrelated task.",
	},
	{
		ID:     "changes-revert",
		Text:   "Run /changes to inspect tracked file diffs, or /revert to roll back uncommitted session edits.",
		Filter: func(ctx Context) bool { return ctx.HasHistory },
	},
	{
		ID:   "sessions-fork",
		Text: "Use /sessions to resume or rename past threads, or /fork to branch the current conversation.",
	},
	{
		ID:   "model",
		Text: "Run /model to switch models, adjust thinking effort, or press F2 to edit standard model aliases.",
	},
	{
		ID:   "usage-stats",
		Text: "Inspect token costs and subscription quota windows with /usage, or inference speed with /stats.",
	},
	{
		ID:   "setup",
		Text: "Run /setup anytime to reconfigure providers, tool policies, MCP servers, or git/PR attribution.",
	},
	{
		ID:   "appearance",
		Text: "Customize status line rows with /statusline and switch color schemes with /theme.",
	},
	{
		ID:     "warnings",
		Text:   "Active warnings detected — run /warnings to inspect workspace or MCP issues and suggested fixes.",
		Filter: func(ctx Context) bool { return ctx.WarningCount > 0 },
	},
	{
		ID:   "tips-toggle",
		Text: "Want a quieter terminal? Run /tips off to hide these tips (or /tips on to bring them back).",
	},
	{
		ID:   "agents-customizations",
		Text: "Add project skills, rules, custom tools, and slash commands under .agents/ to tailor agent workflows.",
	},
	{
		ID:   "workspace-md",
		Text: "Configure workspace defaults, tool/MCP policies, and plugins declaratively in WORKSPACE.md.",
	},
	{
		ID:   "agents-md",
		Text: "Keep repo conventions, build commands, and invariants in AGENTS.md so every session follows them.",
	},
	{
		ID:   "tools-mcp",
		Text: "Run /tools or /mcp to inspect capabilities, authenticate servers, and toggle availability on or off.",
	},
	{
		ID:   "permissions-sandbox",
		Text: "Review and edit allow/deny rules in /permissions and OS sandbox path or network policies in /sandbox.",
	},
	{
		ID:   "providers",
		Text: "Manage model providers, enable models, and edit aliases with F2 in /providers.",
	},
	{
		ID:   "mode-cycle",
		Text: "Press Shift+Tab to cycle permission modes (default, accept_edits, plan, ask, auto).",
	},
	{
		ID:   "mentions-media",
		Text: "Use @file to attach workspace context, or paste images, PDFs, and audio with Ctrl+V / Alt+V.",
	},
	{
		ID:   "shell-exec",
		Text: "Prefix a prompt with !<cmd> to run a shell command directly inside the workspace sandbox.",
	},
	{
		ID:   "headless-exec",
		Text: "Automate TaskSmith in CI or shell scripts with tasksmith exec (or -p) and --output-format jsonl.",
	},
	{
		ID:   "subagents",
		Text: "Run /subagents to inspect live delegated workers, view their output, or cancel background runs.",
	},
	{
		ID: "icons-nerd-font",
		Text: "Using Unicode fallback icons — install a Nerd Font (e.g. JetBrainsMono NF) " +
			"and set cli.icons in /settings for rich icons.",
		Filter: func(ctx Context) bool { return ctx.UsingIconFallback },
	},
}

package shellguard

import (
	"os"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/guard"
	"github.com/masterkeysrd/tasksmith/internal/core/pwsh"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
)

// DefaultMaxOperations is the default maximum number of individual operations
// Guard.Analyze will return before collapsing them into a single compound
// Operation to prevent approval prompt bloat.
const DefaultMaxOperations = 3

// MaxGranularOperations is an alias for DefaultMaxOperations.
const MaxGranularOperations = DefaultMaxOperations

// DefaultProtectedDirs is the default list of protected workspace directories
// where write, delete, or exec operations are marked SafetyUnsafe.
var DefaultProtectedDirs = guard.DefaultProtectedDirs

// Operation represents an evaluation of a command target.
type Operation struct {
	Command    *ParsedCommand // Link back to the AST node (or summary command when collapsed)
	Action     api.ActionType
	Safety     api.SafetyLevel
	Path       string // Resolved virtual CWD or target file
	CWD        string // Virtual CWD at command execution
	IsCompound bool   // True when collapsed from a complex script or > MaxOperations
}

// Config configures a Guard instance.
type Config struct {
	WorkspaceDir string
	// Optional; used for ~ expansion (falls back to os.UserHomeDir once at New() time).
	HomeDir       string
	ProtectedDirs []string // Defaults to DefaultProtectedDirs (.git, .bare, .agents)
	// Additional read-allowed directories outside WorkspaceDir (marked SafetySafe for reads).
	ReadDirs []string
	// Additional read/write/delete-allowed directories outside WorkspaceDir (marked SafetySafe).
	WriteDirs        []string
	PrivateTempDir   bool              // True only when child processes run in an isolated native-sandbox TMPDIR
	MaxOperations    int               // Defaults to DefaultMaxOperations (3)
	Policy           *Policy           // Defaults to DefaultPolicy()
	ShellFlavor      shell.ShellFlavor // Shell syntax flavor ("posix" or "powershell"); defaults to POSIX
	ShellPath        string            // Optional resolved shell executable path for PowerShell AST worker
	PowerShellParser pwsh.Parser       // Optional override for tests or pure-Go PowerShell parser
}

// Guard performs AST-based shell command analysis and permission matching.
type Guard struct {
	workspaceDir   string
	homeDir        string
	protectedDirs  []string
	readDirs       []string
	writeDirs      []string
	privateTempDir bool
	maxOperations  int
	policy         Policy
	shellFlavor    shell.ShellFlavor
	shellPath      string
	pwshParser     pwsh.Parser
}

func cleanDirList(dirs []string, homeDir string) []string {
	if len(dirs) == 0 {
		return nil
	}

	cleaned := make([]string, 0, len(dirs))
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}

		cleaned = append(cleaned, fsutils.ExpandAndCleanPath(d, "", homeDir))
	}

	return cleaned
}

// New constructs a Guard with the provided configuration, applying sensible
// defaults for any omitted fields.
func New(cfg Config) *Guard {
	wsDir := cfg.WorkspaceDir
	if wsDir != "" {
		wsDir = fsutils.NormalizePath(wsDir)
	}

	homeDir := cfg.HomeDir
	if homeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			homeDir = fsutils.NormalizePath(h)
		}
	} else {
		homeDir = fsutils.NormalizePath(homeDir)
	}

	protected := cfg.ProtectedDirs
	if protected == nil {
		protected = DefaultProtectedDirs
	}

	maxOps := cfg.MaxOperations
	if maxOps <= 0 {
		maxOps = DefaultMaxOperations
	}

	policy := defaultPolicy
	if cfg.Policy != nil {
		policy = *cfg.Policy
	}

	flavor := cfg.ShellFlavor
	if flavor == "" {
		flavor = shell.ShellFlavorPOSIX
	}

	pwshParser := cfg.PowerShellParser
	if pwshParser == nil && flavor == shell.ShellFlavorPowerShell {
		pwshParser = pwsh.WorkerForBinary(cfg.ShellPath)
	}

	return &Guard{
		workspaceDir:   wsDir,
		homeDir:        homeDir,
		protectedDirs:  protected,
		readDirs:       cleanDirList(cfg.ReadDirs, homeDir),
		writeDirs:      cleanDirList(cfg.WriteDirs, homeDir),
		privateTempDir: cfg.PrivateTempDir,
		maxOperations:  maxOps,
		policy:         policy,
		shellFlavor:    flavor,
		shellPath:      strings.TrimSpace(cfg.ShellPath),
		pwshParser:     pwshParser,
	}
}

// ShellFlavor returns the shell syntax family configured on this Guard.
func (g *Guard) ShellFlavor() shell.ShellFlavor {
	return g.shellFlavor
}

// ShellPath returns the resolved shell executable path configured on this Guard.
func (g *Guard) ShellPath() string {
	return g.shellPath
}

// ParseScript decomposes commandStr into its executed programs using the Guard's
// configured shell flavor.
func (g *Guard) ParseScript(commandStr string) Script {
	if g.shellFlavor != shell.ShellFlavorPowerShell {
		return ParseScript(commandStr)
	}

	chain, err := g.parseChain(commandStr)
	if err != nil {
		return Script{Opaque: true}
	}

	return scriptFromChain(chain, commandStr)
}

// ParseScriptPtr is a convenience wrapper returning a heap pointer to [Guard.ParseScript].
func (g *Guard) ParseScriptPtr(commandStr string) *Script {
	s := g.ParseScript(commandStr)
	return &s
}

// MatchExcludedCommand reports whether commandStr is safe to exempt from kernel
// sandboxing under patterns using the Guard's configured shell flavor.
func (g *Guard) MatchExcludedCommand(commandStr string, patterns []string) bool {
	if g.shellFlavor != shell.ShellFlavorPowerShell {
		return MatchExcludedCommand(commandStr, patterns)
	}

	if len(patterns) == 0 {
		return false
	}

	chain, err := g.parseChain(commandStr)
	if err != nil {
		return false
	}

	return matchChainExcludedCommand(chain, patterns)
}

// ParseScriptForShell decomposes commandStr using the specified shell flavor.
func ParseScriptForShell(flavor shell.ShellFlavor, shellPath, commandStr string) Script {
	if flavor != shell.ShellFlavorPowerShell {
		return ParseScript(commandStr)
	}

	return New(Config{
		ShellFlavor: shell.ShellFlavorPowerShell,
		ShellPath:   shellPath,
	}).ParseScript(commandStr)
}

// WithoutPrivateTempDir returns a shallow copy of the Guard with
// PrivateTempDir disabled for commands executing outside the native sandbox.
func (g *Guard) WithoutPrivateTempDir() *Guard {
	if !g.privateTempDir {
		return g
	}

	cp := *g
	cp.privateTempDir = false

	return &cp
}

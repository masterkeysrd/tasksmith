package icon

import (
	"sync"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
)

// Mode controls which glyph set the icon registry renders.
type Mode string

const (
	// ModeAuto resolves to ModeNerd or ModeUnicode via terminal detection.
	ModeAuto Mode = "auto"
	// ModeNerd renders Nerd Font glyphs (requires a Nerd Font or built-in symbols).
	ModeNerd Mode = "nerd"
	// ModeUnicode renders single-cell BMP Unicode fallback glyphs.
	ModeUnicode Mode = "unicode"
	// ModeASCII renders pure 7-bit ASCII fallback glyphs.
	ModeASCII Mode = "ascii"
)

var modeStore = sync.OnceValue(func() *kites.Store[Mode] {
	return kites.Create(ModeNerd)
})

// ResolvedMode returns the currently active resolved icon mode (nerd, unicode, or ascii).
func ResolvedMode() Mode {
	return modeStore().Get()
}

// UseMode subscribes a component to the active resolved icon mode.
func UseMode() Mode {
	return kites.Use(modeStore(), func(m Mode) Mode {
		return m
	})
}

// UseGlyph subscribes a component to the active icon mode and returns the resolved string for g.
func UseGlyph(g Glyph) string {
	return g.For(UseMode())
}

// SetMode updates the active icon mode. ModeAuto runs terminal auto-detection.
func SetMode(m Mode) {
	resolved := m
	if m == ModeAuto {
		resolved = DetectMode()
	}

	switch resolved {
	case ModeNerd, ModeUnicode, ModeASCII:
	default:
		resolved = ModeNerd
	}

	modeStore().Set(func(Mode) Mode {
		return resolved
	})
}

// Glyph defines the three representation variants for a UI icon.
type Glyph struct {
	Nerd    string
	Unicode string
	ASCII   string
}

// For returns the glyph string corresponding to mode.
func (g Glyph) For(mode Mode) string {
	switch mode {
	case ModeUnicode:
		return g.Unicode
	case ModeASCII:
		return g.ASCII
	default:
		return g.Nerd
	}
}

func iconFC(name string, g Glyph) kx.Component[kx.NoProps] {
	return kx.FC(name, func(_ kx.NoProps) kx.Node {
		return kx.Text(g.For(UseMode()))
	})
}

var (
	// CheckGlyph is the mode-aware glyph used for success indicators.
	CheckGlyph = Glyph{Nerd: "✔", Unicode: "✓", ASCII: "+"}
	// WarningGlyph is the mode-aware glyph used for warning indicators.
	WarningGlyph = Glyph{Nerd: "󰀦", Unicode: "!", ASCII: "!"}
	// ErrorGlyph is the mode-aware glyph used for error indicators.
	ErrorGlyph = Glyph{Nerd: "✖", Unicode: "×", ASCII: "x"}
	// SyncGlyph is the mode-aware glyph used for connecting or syncing indicators.
	SyncGlyph = Glyph{Nerd: "⟳", Unicode: "⟳", ASCII: "~"}
	// CircleOutlineGlyph is the mode-aware glyph used for idle or disconnected indicators.
	CircleOutlineGlyph = Glyph{Nerd: "○", Unicode: "○", ASCII: "o"}
	// CircleFilledGlyph is the mode-aware glyph used for active or selected radio indicators.
	CircleFilledGlyph = Glyph{Nerd: "●", Unicode: "●", ASCII: "*"}
	// TodoPendingGlyph is the mode-aware glyph used for pending checklist items.
	TodoPendingGlyph = Glyph{Nerd: "󰄱", Unicode: "□", ASCII: "-"}
	// TodoActiveGlyph is the mode-aware glyph used for in-progress checklist items.
	TodoActiveGlyph = Glyph{Nerd: "󰄮", Unicode: "■", ASCII: "*"}
	// TodoDoneGlyph is the mode-aware glyph used for completed checklist items.
	TodoDoneGlyph = Glyph{Nerd: "󰄲", Unicode: "✓", ASCII: "+"}
)

var (
	// Check is a success icon.
	Check = iconFC("IconCheck", CheckGlyph)
	// Info is an information icon.
	Info = iconFC("IconInfo", Glyph{Nerd: "ℹ", Unicode: "i", ASCII: "i"})
	// Warning is a warning icon.
	Warning = iconFC("IconWarning", WarningGlyph)
	// Error is an error icon.
	Error = iconFC("IconError", ErrorGlyph)
	// Sync is a connecting/syncing icon.
	Sync = iconFC("IconSync", SyncGlyph)
	// CircleOutline is an idle/disconnected circle icon.
	CircleOutline = iconFC("IconCircleOutline", CircleOutlineGlyph)
	// CircleFilled is an active/selected circle icon.
	CircleFilled = iconFC("IconCircleFilled", CircleFilledGlyph)
	// TodoPending is a pending checklist item icon.
	TodoPending = iconFC("IconTodoPending", TodoPendingGlyph)
	// TodoActive is an in-progress checklist item icon.
	TodoActive = iconFC("IconTodoActive", TodoActiveGlyph)
	// TodoDone is a completed checklist item icon.
	TodoDone = iconFC("IconTodoDone", TodoDoneGlyph)
	// ChevronRight is a right-pointing chevron.
	ChevronRight = iconFC("IconChevronRight", Glyph{Nerd: "▶", Unicode: "▸", ASCII: ">"})
	// ChevronDown is a down-pointing chevron.
	ChevronDown = iconFC("IconChevronDown", Glyph{Nerd: "▼", Unicode: "▾", ASCII: "v"})
	// Calendar is a calendar icon.
	Calendar = iconFC("IconCalendar", Glyph{Nerd: "󰃭", Unicode: "▪", ASCII: "#"})
	// History is a history clock icon.
	History = iconFC("IconHistory", Glyph{Nerd: "󰑮", Unicode: "↺", ASCII: "@"})
	// Robot is a robot icon.
	Robot = iconFC("IconRobot", Glyph{Nerd: "󰚩", Unicode: "◆", ASCII: "*"})
	// Pencil is a pencil/ruler icon.
	Pencil = iconFC("IconPencil", Glyph{Nerd: "󰅩", Unicode: "✎", ASCII: "*"})
	// File is a default file/document icon.
	File = iconFC("IconFile", Glyph{Nerd: "󰈔", Unicode: "▪", ASCII: "-"})
	// Wrench is a wrench/hammer icon.
	Wrench = iconFC("IconWrench", Glyph{Nerd: "󰦌", Unicode: "⚙", ASCII: "*"})
	// Package is a package/box icon.
	Package = iconFC("IconPackage", Glyph{Nerd: "󰏗", Unicode: "▪", ASCII: "#"})
	// Network is a network node / MCP icon.
	Network = iconFC("IconNetwork", Glyph{Nerd: "󰚯", Unicode: "◎", ASCII: "@"})
	// Folder is a folder/project icon.
	Folder = iconFC("IconFolder", Glyph{Nerd: "󰉋", Unicode: "▸", ASCII: "d"})
	// AppleKeyboardCommand is a terminal/command icon.
	AppleKeyboardCommand = iconFC("IconCommand", Glyph{Nerd: "󰘳", Unicode: "⌘", ASCII: ">"})
	// Plugin is a plugin/puzzle icon.
	Plugin = iconFC("IconPlugin", Glyph{Nerd: "󰚰", Unicode: "◆", ASCII: "*"})
	// Cog is a settings gear icon.
	Cog = iconFC("IconCog", Glyph{Nerd: "󰒓", Unicode: "⚙", ASCII: "*"})
	// Shield is a shield/security icon.
	Shield = iconFC("IconShield", Glyph{Nerd: "󰒃", Unicode: "◆", ASCII: "#"})
	// Lock is a lock/strict icon.
	Lock = iconFC("IconLock", Glyph{Nerd: "󰌆", Unicode: "▪", ASCII: "#"})
	// Fire is an analytics/fire icon.
	Fire = iconFC("IconFire", Glyph{Nerd: "󰈸", Unicode: "◆", ASCII: "*"})
	// Exit is an exit/quit icon.
	Exit = iconFC("IconExit", Glyph{Nerd: "󰗼", Unicode: "›", ASCII: ">"})
	// Checkmark is a checkmark icon.
	Checkmark = iconFC("IconCheckmark", Glyph{Nerd: "󰄬", Unicode: "✓", ASCII: "+"})
	// Alert is an alert icon.
	Alert = iconFC("IconAlert", WarningGlyph)
	// Database is a database/provider icon.
	Database = iconFC("IconDatabase", Glyph{Nerd: "󰒋", Unicode: "◎", ASCII: "#"})
	// GitBranch is a git branch icon.
	GitBranch = iconFC("IconGitBranch", Glyph{Nerd: "", Unicode: "⎇", ASCII: "*"})
	// Server is a server icon.
	Server = iconFC("IconServer", Glyph{Nerd: "󰟀", Unicode: "◎", ASCII: "@"})
	// CPU is a cpu icon.
	CPU = iconFC("IconCPU", Glyph{Nerd: "󰍛", Unicode: "▪", ASCII: "*"})
	// User is a user/profile icon.
	User = iconFC("IconUser", Glyph{Nerd: "", Unicode: "◎", ASCII: "@"})
	// MoveDown is an input/download arrow icon.
	MoveDown = iconFC("IconMoveDown", Glyph{Nerd: "↓", Unicode: "↓", ASCII: "v"})
	// MoveUp is an output/upload arrow icon.
	MoveUp = iconFC("IconMoveUp", Glyph{Nerd: "↑", Unicode: "↑", ASCII: "^"})
	// Lightning is a lightning/fast icon.
	Lightning = iconFC("IconLightning", Glyph{Nerd: "󱐋", Unicode: "›", ASCII: "!"})
	// Plus is an add/plus icon.
	Plus = iconFC("IconPlus", Glyph{Nerd: "", Unicode: "+", ASCII: "+"})
	// Search is a search/magnifying glass icon.
	Search = iconFC("IconSearch", Glyph{Nerd: "", Unicode: "◎", ASCII: "?"})
	// Directory is a directory/folder icon.
	Directory = iconFC("IconDirectory", Glyph{Nerd: "", Unicode: "▸", ASCII: "d"})
	// DirectoryOpen is an open directory/folder icon.
	DirectoryOpen = iconFC("IconDirectoryOpen", Glyph{Nerd: "", Unicode: "▾", ASCII: "d"})
	// FontAwesomeTerminal is a terminal prompt icon.
	FontAwesomeTerminal = iconFC("IconTerminal", Glyph{Nerd: "", Unicode: "›", ASCII: ">"})
	// Globe is a globe/web/internet icon.
	Globe = iconFC("IconGlobe", Glyph{Nerd: "󰖟", Unicode: "◎", ASCII: "@"})
)

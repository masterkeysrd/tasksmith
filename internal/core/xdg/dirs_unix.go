//go:build !windows

package xdg

func defaultDirFor(varType VarType) string {
	switch varType {
	case VarTypeConfig:
		return "$HOME/.config"
	case VarTypeData:
		return "$HOME/.local/share"
	case VarTypeState:
		return "$HOME/.local/state"
	case VarTypeCache:
		return "$HOME/.cache"
	case VarTypeRuntime:
		return "$HOME/.local/state"
	default:
		return ""
	}
}

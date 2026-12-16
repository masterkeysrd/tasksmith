//go:build windows

package xdg

func defaultDirFor(varType VarType) string {
	switch varType {
	case VarTypeConfig, VarTypeData, VarTypeState, VarTypeRuntime:
		return "$LOCALAPPDATA"
	case VarTypeCache:
		return "$TEMP"
	default:
		return ""
	}
}

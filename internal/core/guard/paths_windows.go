//go:build windows

package guard

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
)

// DefaultSensitivePaths is the list of system directory prefixes that are always
// classified as SafetyUnsafe even for read-only operations.
var DefaultSensitivePaths = defaultSensitivePaths(os.Getenv)

func defaultSensitivePaths(getenv func(string) string) []string {
	if getenv == nil {
		getenv = os.Getenv
	}

	sysRoot := strings.TrimSpace(getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}

	progData := strings.TrimSpace(getenv("ProgramData"))
	if progData == "" {
		progData = `C:\ProgramData`
	}

	sysDrive := strings.TrimSpace(getenv("SystemDrive"))
	if sysDrive == "" {
		if len(sysRoot) >= 2 && isASCIILetter(sysRoot[0]) && sysRoot[1] == ':' {
			sysDrive = sysRoot[:2]
		} else {
			sysDrive = "C:"
		}
	}

	if len(sysDrive) == 2 && isASCIILetter(sysDrive[0]) && sysDrive[1] == ':' {
		sysDrive += `\`
	}

	return []string{
		fsutils.NormalizePath(sysRoot),
		fsutils.NormalizePath(progData),
		fsutils.NormalizePath(filepath.Join(sysDrive, "Users", "Default")),
	}
}

func userCredentialPaths(homeDir string, getenv func(string) string) []string {
	if getenv == nil {
		getenv = os.Getenv
	}

	var out []string

	if appData := strings.TrimSpace(getenv("APPDATA")); appData != "" {
		out = append(
			out,
			fsutils.NormalizePath(filepath.Join(appData, "Microsoft", "Protect")),
			fsutils.NormalizePath(filepath.Join(appData, "Microsoft", "Credentials")),
		)
	}

	if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
		out = append(
			out,
			fsutils.NormalizePath(filepath.Join(localAppData, "Microsoft", "Credentials")),
			fsutils.NormalizePath(filepath.Join(localAppData, "Microsoft", "Vault")),
		)
	}

	if homeDir != "" {
		homeClean := fsutils.NormalizePath(homeDir)

		for _, rel := range []string{
			filepath.Join("AppData", "Roaming", "Microsoft", "Protect"),
			filepath.Join("AppData", "Roaming", "Microsoft", "Credentials"),
			filepath.Join("AppData", "Local", "Microsoft", "Credentials"),
			filepath.Join("AppData", "Local", "Microsoft", "Vault"),
		} {
			out = append(out, filepath.Join(homeClean, rel))
		}
	}

	return out
}

func isSecretEnvFile(name string) bool {
	lower := strings.ToLower(name)
	if lower == ".env" || strings.HasPrefix(lower, ".env.") {
		return !isSafeEnvTemplateSuffix(lower)
	}

	return false
}

func pathsEqual(a, b string) bool {
	return fsutils.PathsEqual(a, b)
}

func nameEqual(a, b string) bool {
	return fsutils.NameEqual(a, b)
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

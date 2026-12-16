//go:build !windows

package guard

import (
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
)

// DefaultSensitivePaths is the list of system directory prefixes that are always
// classified as SafetyUnsafe even for read-only operations.
var DefaultSensitivePaths = []string{
	"/etc",
	"/private/etc",
	"/System",
	"/proc",
	"/sys",
	"/dev",
	"/boot",
	"/root",
	"/var/root",
}

func defaultSensitivePaths(_ func(string) string) []string {
	return slices.Clone(DefaultSensitivePaths)
}

func userCredentialPaths(_ string, _ func(string) string) []string {
	return nil
}

func isSecretEnvFile(name string) bool {
	if name == ".env" || strings.HasPrefix(name, ".env.") {
		return !isSafeEnvTemplateSuffix(name)
	}

	return false
}

func pathsEqual(a, b string) bool {
	return fsutils.PathsEqual(a, b)
}

func nameEqual(a, b string) bool {
	return fsutils.NameEqual(a, b)
}

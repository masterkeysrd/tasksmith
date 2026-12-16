//go:build windows

package sandboxcfg

import "strings"

func dedupKey(v string) string {
	return strings.ToLower(v)
}

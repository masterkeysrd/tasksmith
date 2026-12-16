//go:build !windows

package sandboxcfg

func dedupKey(v string) string {
	return v
}

//go:build !windows

package sandbox

type nativeSession struct{}

func (n *nativeSession) init(_ *session) error { return nil }

func (n *nativeSession) close() error { return nil }

func (n *nativeSession) pipeConfig() (string, string) { return "", "" }

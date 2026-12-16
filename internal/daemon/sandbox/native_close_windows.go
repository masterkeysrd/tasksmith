//go:build windows

package sandbox

type nativeSession struct {
	win *winNativeState
}

func (n *nativeSession) init(s *session) error {
	st, err := initNativeWindows(s)
	if err != nil {
		return err
	}

	n.win = st

	return nil
}

func (n *nativeSession) close() error {
	if n.win == nil {
		return nil
	}

	err := n.win.close()
	n.win = nil

	return err
}

func (n *nativeSession) pipeConfig() (string, string) {
	if n.win == nil {
		return "", ""
	}

	return n.win.pipeName, n.win.pipeSDDL
}

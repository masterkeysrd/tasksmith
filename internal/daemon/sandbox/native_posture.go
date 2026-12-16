//go:build darwin || linux || windows

package sandbox

func (s *session) networkPostureLocked() (NetworkPolicy, int) {
	port := 0
	if s.netProxy != nil {
		port = s.netProxy.Port()
	}

	return s.cfg.Network, port
}

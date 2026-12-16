//go:build !windows

package sandbox

func (p *Proxy) listenPipe(_ ProxyConfig) error { return nil }

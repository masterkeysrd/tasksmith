//go:build windows

package sandbox

import (
	"fmt"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

const proxyPipeBufferSize = 64 * 1024

func (p *Proxy) listenPipe(cfg ProxyConfig) error {
	if cfg.PipeName == "" {
		return nil
	}

	pl, err := sys.ListenNamedPipe(cfg.PipeName, cfg.PipeSDDL, proxyPipeBufferSize)
	if err != nil {
		return fmt.Errorf("sandbox: proxy pipe listen %q: %w", cfg.PipeName, err)
	}

	p.pipeName = cfg.PipeName
	p.pipe = pl

	return nil
}

// Package builtins registers the built-in MCP server modules.
package builtins

import (
	"github.com/masterkeysrd/tasksmith/internal/mcpserver"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/browser"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/computer"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile"
)

func init() {
	mcpserver.Register(browser.Spec())
	mcpserver.Register(computer.Spec())
	mcpserver.Register(mobile.Spec())
}

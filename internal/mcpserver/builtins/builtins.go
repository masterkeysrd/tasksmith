// Package builtins registers the built-in MCP server modules.
package builtins

import (
	"github.com/masterkeysrd/tasksmith/internal/mcpserver"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/browser"
)

func init() {
	mcpserver.Register(browser.Spec())
}

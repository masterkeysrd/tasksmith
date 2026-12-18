package mcpserver_test

import (
	"context"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRegistry(t *testing.T) {
	var registry mcpserver.Registry

	if _, ok := registry.Lookup("missing"); ok || len(registry.List()) != 0 {
		t.Fatal("expected an empty registry")
	}

	run := func(context.Context, []string, mcp.Transport) error { return nil }
	registry.Register(mcpserver.ServerSpec{Name: "z", Run: run})
	registry.Register(mcpserver.ServerSpec{Name: "a", Run: run})

	list := registry.List()
	if len(list) != 2 ||
		list[0].Name != "a" ||
		list[1].Name != "z" {
		t.Fatalf("unexpected order: %v", list)
	}

	list[0].Name = "changed"

	spec, ok := registry.Lookup("a")
	if !ok || spec.Name != "a" {
		t.Fatalf("lookup returned %v, %v", spec, ok)
	}

	defer func() {
		if recover() == nil {
			t.Fatal("duplicate registration was accepted")
		}
	}()

	registry.Register(spec)
}

package mcpserver

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type FlagSpec struct {
	Name        string
	Description string
	Destructive bool
}

type ServerSpec struct {
	Name        string
	Description string
	Flags       []FlagSpec
	Run         func(ctx context.Context, args []string, transport mcp.Transport) error
}

type Registry struct {
	mu      sync.RWMutex
	servers map[string]ServerSpec
}

func (r *Registry) Register(spec ServerSpec) {
	if strings.TrimSpace(spec.Name) == "" || spec.Run == nil {
		panic("mcpserver: registration requires a name and run function")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.servers == nil {
		r.servers = make(map[string]ServerSpec)
	}

	if _, exists := r.servers[spec.Name]; exists {
		panic("mcpserver: duplicate server " + spec.Name)
	}

	r.servers[spec.Name] = spec
}

func (r *Registry) Lookup(name string) (ServerSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	spec, ok := r.servers[name]

	return spec, ok
}

func (r *Registry) List() []ServerSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return slices.SortedFunc(maps.Values(r.servers), func(a, b ServerSpec) int {
		return strings.Compare(a.Name, b.Name)
	})
}

var DefaultRegistry Registry

func Register(spec ServerSpec) {
	DefaultRegistry.Register(spec)
}

func Lookup(name string) (ServerSpec, bool) {
	return DefaultRegistry.Lookup(name)
}

func List() []ServerSpec {
	return DefaultRegistry.List()
}

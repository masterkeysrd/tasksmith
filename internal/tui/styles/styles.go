package styles

import (
	"reflect"
	"sync"

	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type sheetCacheKey struct {
	fn  uintptr
	typ reflect.Type
}

type cachedSheet struct {
	scheme *theme.Scheme
	sheet  any
}

var (
	sheetCacheMu sync.RWMutex
	sheetCache   = make(map[sheetCacheKey]cachedSheet)
)

// Use returns a stylesheet built from the active theme scheme, caching the
// result per builder function for the lifetime of that scheme pointer so
// repeated mounts across component instances reuse the same stylesheet.
func Use[T any](build func(*theme.Scheme) T) T {
	scheme := theme.UseTheme()
	key := sheetCacheKey{
		fn:  reflect.ValueOf(build).Pointer(),
		typ: reflect.TypeFor[T](),
	}

	sheetCacheMu.RLock()
	entry, ok := sheetCache[key]
	sheetCacheMu.RUnlock()

	if ok && entry.scheme == scheme {
		return entry.sheet.(T)
	}

	built := build(scheme)

	sheetCacheMu.Lock()
	sheetCache[key] = cachedSheet{
		scheme: scheme,
		sheet:  built,
	}
	sheetCacheMu.Unlock()

	return built
}

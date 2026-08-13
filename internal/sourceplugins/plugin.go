package sourceplugins

import (
	"context"
	"fmt"
	"sync"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

type Fetcher interface {
	Get(ctx context.Context, url string) ([]byte, string, error)
}

type Plugin interface {
	ID() string
	Load(ctx context.Context, src config.Source, fetcher Fetcher) (feed.Parsed, error)
}

var (
	mu       sync.RWMutex
	registry = map[string]Plugin{}
)

func Register(p Plugin) {
	mu.Lock()
	defer mu.Unlock()
	if p == nil || p.ID() == "" {
		panic("sourceplugins: invalid plugin")
	}
	if _, exists := registry[p.ID()]; exists {
		panic("sourceplugins: duplicate plugin " + p.ID())
	}
	registry[p.ID()] = p
}

func Get(id string) (Plugin, bool) {
	mu.RLock()
	defer mu.RUnlock()
	p, ok := registry[id]
	return p, ok
}

func Load(ctx context.Context, src config.Source, fetcher Fetcher) (feed.Parsed, error) {
	p, ok := Get(src.Plugin)
	if !ok {
		return feed.Parsed{}, fmt.Errorf("unknown source plugin %q", src.Plugin)
	}
	return p.Load(ctx, src, fetcher)
}

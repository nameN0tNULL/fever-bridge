package catalog

import (
	"context"
	"fmt"
	"sync"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/database"
	"github.com/nameN0tNULL/fever-bridge/internal/githubconfig"
)

type Catalog struct {
	mu     sync.RWMutex
	cfg    config.Config
	db     *database.Store
	github *githubconfig.Store
}

func New(ctx context.Context, fallback config.Config, db *database.Store, github *githubconfig.Store) (*Catalog, error) {
	c := &Catalog{cfg: cloneConfig(fallback), db: db, github: github}
	if db != nil && db.Enabled() {
		if err := db.SeedSources(ctx, fallback); err != nil {
			return nil, fmt.Errorf("seed PostgreSQL sources: %w", err)
		}
		cfg, err := db.LoadConfig(ctx)
		if err != nil {
			return nil, fmt.Errorf("load PostgreSQL sources: %w", err)
		}
		c.cfg = cloneConfig(cfg)
	}
	return c, nil
}

func (c *Catalog) Config() config.Config {
	if c == nil {
		return config.Config{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneConfig(c.cfg)
}

func (c *Catalog) Save(ctx context.Context, cfg config.Config, message string) error {
	if c == nil {
		return fmt.Errorf("source catalog is not configured")
	}
	if c.db != nil && c.db.Enabled() {
		if err := c.db.ReplaceSources(ctx, cfg); err != nil {
			return err
		}
		c.set(cfg)
		return nil
	}
	if c.github != nil && c.github.Enabled() {
		if err := c.github.Save(ctx, config.MarshalYAML(cfg), message); err != nil {
			return err
		}
		c.set(cfg)
		return nil
	}
	return fmt.Errorf("persistence is not configured; set DATABASE_URL or GitHub persistence variables")
}

func (c *Catalog) Writable() bool {
	if c == nil {
		return false
	}
	return (c.db != nil && c.db.Enabled()) || (c.github != nil && c.github.Enabled())
}

func (c *Catalog) Backend() string {
	if c == nil {
		return "memory"
	}
	if c.db != nil && c.db.Enabled() {
		return "postgresql"
	}
	if c.github != nil && c.github.Enabled() {
		return "github"
	}
	return "memory"
}

func (c *Catalog) Database() *database.Store {
	if c == nil {
		return nil
	}
	return c.db
}

func (c *Catalog) set(cfg config.Config) {
	c.mu.Lock()
	c.cfg = cloneConfig(cfg)
	c.mu.Unlock()
}

func cloneConfig(in config.Config) config.Config {
	out := in
	out.Sources = append([]config.Source(nil), in.Sources...)
	return out
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/admin"
	"github.com/nameN0tNULL/fever-bridge/internal/app"
	"github.com/nameN0tNULL/fever-bridge/internal/catalog"
	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/database"
	"github.com/nameN0tNULL/fever-bridge/internal/githubconfig"
)

func main() {
	configPath := env("CONFIG_PATH", "config/sources.yaml")
	cfg, err := config.LoadYAML(configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	githubStore := githubconfig.New(
		os.Getenv("GITHUB_REPOSITORY"),
		env("GITHUB_BRANCH", "main"),
		env("GITHUB_CONFIG_PATH", configPath),
		os.Getenv("GITHUB_TOKEN"),
	)
	// GitHub remains a migration/fallback source when PostgreSQL is not yet
	// configured. Once DATABASE_URL is set, PostgreSQL becomes authoritative.
	if githubStore.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		data, _, loadErr := githubStore.Load(ctx)
		cancel()
		if loadErr != nil {
			log.Printf("GitHub config load failed; using deployed config: %v", loadErr)
		} else if remoteCfg, parseErr := config.ParseYAML(bytes.NewReader(data)); parseErr != nil {
			log.Printf("GitHub config parse failed; using deployed config: %v", parseErr)
		} else {
			cfg = remoteCfg
		}
	}

	var db *database.Store
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		db, err = database.Open(ctx, dsn)
		cancel()
		if err != nil {
			log.Fatalf("database startup failed: %v", err)
		}
		defer db.Close()

		ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
		if pruneErr := db.Prune(ctx); pruneErr != nil {
			log.Printf("database prune warning: %v", pruneErr)
		}
		cancel()

		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		if stats, statsErr := db.Stats(ctx); statsErr != nil {
			log.Printf("database stats warning: %v", statsErr)
		} else {
			log.Printf("database storage bytes=%d sources=%d feed_items=%d item_states=%d", stats.DatabaseBytes, stats.Sources, stats.FeedItems, stats.ItemStates)
		}
		cancel()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	cat, err := catalog.New(ctx, cfg, db, githubStore)
	cancel()
	if err != nil {
		log.Fatal(err)
	}

	srv, err := app.New(cat, db)
	if err != nil {
		log.Fatal(err)
	}

	appHandler := admin.New(
		srv.Handler(),
		cat,
		env("ADMIN_USERNAME", "admin"),
		os.Getenv("ADMIN_PASSWORD"),
	)

	// Keep Render's health check lightweight and non-secret while making the
	// selected persistence backend observable. Database connectivity failures
	// are reported in JSON but do not turn the endpoint into a restart loop.
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
			payload := map[string]any{
				"status":      "ok",
				"persistence": cat.Backend(),
			}
			if db != nil && db.Enabled() {
				ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
				stats, statsErr := db.Stats(ctx)
				cancel()
				if statsErr != nil {
					payload["status"] = "degraded"
					payload["database_ok"] = false
				} else {
					payload["database_ok"] = true
					payload["database"] = stats
				}
			} else {
				payload["database_ok"] = false
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(payload)
			return
		}
		appHandler.ServeHTTP(w, r)
	})

	port := env("PORT", "8080")
	addr := ":" + port
	app.LogStartup(addr, cat.Config())
	log.Printf("source persistence backend: %s", cat.Backend())
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(server.ListenAndServe())
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

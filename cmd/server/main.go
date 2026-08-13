package main

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/admin"
	"github.com/nameN0tNULL/fever-bridge/internal/app"
	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/githubconfig"
)

func main() {
	configPath := env("CONFIG_PATH", "config/sources.yaml")
	cfg, err := config.LoadYAML(configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	store := githubconfig.New(
		os.Getenv("GITHUB_REPOSITORY"),
		env("GITHUB_BRANCH", "main"),
		env("GITHUB_CONFIG_PATH", configPath),
		os.Getenv("GITHUB_TOKEN"),
	)
	if store.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		data, _, loadErr := store.Load(ctx)
		cancel()
		if loadErr != nil {
			log.Printf("GitHub config load failed; using deployed config: %v", loadErr)
		} else if remoteCfg, parseErr := config.ParseYAML(bytes.NewReader(data)); parseErr != nil {
			log.Printf("GitHub config parse failed; using deployed config: %v", parseErr)
		} else {
			cfg = remoteCfg
		}
	}

	srv, err := app.New(cfg)
	if err != nil {
		log.Fatal(err)
	}

	handler := admin.New(
		srv.Handler(),
		cfg,
		store,
		env("ADMIN_USERNAME", "admin"),
		os.Getenv("ADMIN_PASSWORD"),
	)

	port := env("PORT", "8080")
	addr := ":" + port
	app.LogStartup(addr, cfg)
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(server.ListenAndServe())
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

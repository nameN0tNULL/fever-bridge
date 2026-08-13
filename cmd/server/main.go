package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/app"
	"github.com/nameN0tNULL/fever-bridge/internal/config"
)

func main() {
	configPath := env("CONFIG_PATH", "config/sources.yaml")
	cfg, err := config.LoadYAML(configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	srv, err := app.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	port := env("PORT", "8080")
	addr := ":" + port
	app.LogStartup(addr, cfg)
	server := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(server.ListenAndServe())
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

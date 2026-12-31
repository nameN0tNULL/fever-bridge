package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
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
		os.Getenv("GITHUB_REPOSITORY"), env("GITHUB_BRANCH", "main"),
		env("GITHUB_CONFIG_PATH", configPath), os.Getenv("GITHUB_TOKEN"),
	)
	if githubStore.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		data, _, loadErr := githubStore.Load(ctx)
		cancel()
		if loadErr != nil {
			log.Print("GitHub config load failed; using deployed config")
		} else if remoteCfg, parseErr := config.ParseYAML(bytes.NewReader(data)); parseErr != nil {
			log.Print("GitHub config parse failed; using deployed config")
		} else {
			cfg = remoteCfg
		}
	}

	dsn, err := databaseDSN()
	if err != nil {
		log.Print("PostgreSQL environment configuration is incomplete or invalid")
		serve(&setupGate{message:"数据库连接变量不完整或无效，请检查 Render Environment 后重新部署。"})
		return
	}
	legacy := os.Getenv("ADMIN_PASSWORD") != "" && os.Getenv("FEVER_PASSWORD") != "" && len(os.Getenv("RSS_TOKEN")) >= 24
	var db *database.Store
	if dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		db, err = database.Open(ctx, dsn)
		cancel()
		if err != nil {
			// Connection errors can include host/user details; never log DSN or credentials.
			log.Print("PostgreSQL connection or migration failed; awaiting configuration")
			serve(&setupGate{message:"无法连接或初始化 PostgreSQL，请检查连接地址、账号密码、数据库权限及 TLS 配置，然后重新部署。"})
			return
		}
		defer db.Close()
	} else if !legacy {
		serve(&setupGate{message:"尚未配置 PostgreSQL。请先在 Render Environment 设置 DATABASE_URL，或填写 PGHOST、PGPORT、PGDATABASE、PGUSER、PGPASSWORD 和 PGSSLMODE，再重新部署。"})
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	cat, err := catalog.New(ctx, cfg, db, githubStore)
	cancel()
	if err != nil {
		log.Print("PostgreSQL source catalog initialization failed")
		serve(&setupGate{message:"数据库已连接，但订阅源初始化失败，请检查数据库权限后重新部署。"})
		return
	}

	if db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cred, loadErr := db.LoadCredentials(ctx)
		cancel()
		if loadErr != nil {
			log.Print("Credential configuration unavailable")
			serve(&setupGate{message:"无法读取数据库中的初始化状态，请检查数据库后重新部署。"})
			return
		}
		if cred != nil {
			prune(db)
			handler, err := readyHandler(cat, db, cred)
			if err != nil { log.Fatal("could not activate service") }
			serve(handler)
			return
		}
		if !legacy {
			token := os.Getenv("SETUP_TOKEN")
			message := ""
			if len(token) < 24 {
				message = "数据库已连接。请先在 Render Environment 设置至少 24 字符的随机 SETUP_TOKEN，然后重新部署。"
			}
			serve(&setupGate{db:db, cat:cat, token:token, message:message})
			return
		}
		prune(db)
	}

	// Preserve compatibility with existing deployments configured entirely by
	// environment variables. Database-backed setup credentials take precedence.
	handler, err := readyHandler(cat, db, nil)
	if err != nil { log.Fatal("could not activate legacy service") }
	serve(handler)
}

func prune(db *database.Store) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.Prune(ctx); err != nil {
		log.Print("database prune warning")
	}
}

func readyHandler(cat *catalog.Catalog, db *database.Store, cred *database.Credentials) (http.Handler, error) {
	var srv *app.Server
	var err error
	var appHandler http.Handler
	if cred != nil {
		srv, err = app.NewWithCredentials(cat, db, cred)
		if err != nil { return nil, err }
		appHandler = admin.NewWithVerifier(srv.Handler(), cat, cred.ValidAdmin)
	} else {
		srv, err = app.New(cat, db)
		if err != nil { return nil, err }
		appHandler = admin.New(srv.Handler(), cat, env("ADMIN_USERNAME", "admin"), os.Getenv("ADMIN_PASSWORD"))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.StartRefreshScheduler()
		if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
			payload := map[string]any{"status":"ok", "persistence":cat.Backend(), "initialized":true}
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
	}), nil
}

// DATABASE_URL takes precedence. Otherwise construct a URL from standard
// PostgreSQL environment variables, correctly escaping passwords and usernames.
func databaseDSN() (string, error) {
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		return dsn, nil
	}
	host, name, user, pass := strings.TrimSpace(os.Getenv("PGHOST")), strings.TrimSpace(os.Getenv("PGDATABASE")), strings.TrimSpace(os.Getenv("PGUSER")), os.Getenv("PGPASSWORD")
	if host == "" && name == "" && user == "" && pass == "" && os.Getenv("PGPORT") == "" {
		return "", nil
	}
	if host == "" || name == "" || user == "" || pass == "" {
		return "", fmt.Errorf("incomplete PostgreSQL environment")
	}
	port := env("PGPORT", "5432")
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return "", fmt.Errorf("invalid PGPORT")
	}
	mode := env("PGSSLMODE", "require")
	switch mode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return "", fmt.Errorf("invalid PGSSLMODE")
	}
	uri := url.URL{Scheme:"postgresql", Host:net.JoinHostPort(strings.Trim(host,"[]"),port),
		User:url.UserPassword(user, pass), Path:"/"+name, RawPath:"/"+url.PathEscape(name)}
	q := uri.Query()
	q.Set("sslmode",mode)
	uri.RawQuery = q.Encode()
	return uri.String(), nil
}

func serve(handler http.Handler) {
	addr := ":" + env("PORT","8080")
	log.Printf("FeverBridge HTTP listening on %s", addr)
	server := &http.Server{Addr:addr, Handler:handler, ReadHeaderTimeout:5*time.Second, ReadTimeout:20*time.Second, WriteTimeout:60*time.Second, IdleTimeout:60*time.Second}
	log.Fatal(server.ListenAndServe())
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" { return v }
	return d
}

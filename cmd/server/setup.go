package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/catalog"
	"github.com/nameN0tNULL/fever-bridge/internal/database"
)

// setupGate serves a fail-closed initialization page until credentials are
// persisted. After a successful claim, every request uses the normal handler.
type setupGate struct {
	mu sync.RWMutex
	ready http.Handler
	db *database.Store
	cat *catalog.Catalog
	token, message string
}

type setupView struct {
	CanSetup, Success bool
	Message, AdminUser, FeverUser, FeverPass, RSS string
}

func (g *setupGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.RLock()
	ready := g.ready
	g.mu.RUnlock()
	if ready != nil {
		ready.ServeHTTP(w, r)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/healthz":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":"setup_required", "initialized":false,
			"database_ok":g.db != nil && g.db.Enabled(), "persistence":"pending",
		})
	case r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/setup"):
		http.Redirect(w,r,"/setup/",http.StatusSeeOther)
	case r.Method == http.MethodGet && r.URL.Path == "/setup/":
		g.render(w, http.StatusOK, setupView{CanSetup:g.canSetup(), Message:g.message})
	case r.Method == http.MethodPost && r.URL.Path == "/setup/":
		g.initialize(w,r)
	default:
		http.NotFound(w,r)
	}
}

func (g *setupGate) canSetup() bool {
	return g.db != nil && g.db.Enabled() && g.cat != nil && len(g.token) >= 24
}

func (g *setupGate) render(w http.ResponseWriter, status int, v setupView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := setupPage.Execute(w,v); err != nil { log.Print("setup template response failed") }
}

func tokenEqual(a,b string) bool {
	x,y := sha256.Sum256([]byte(a)),sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:],y[:]) == 1
}
func randomToken() (string,error) {
	var b [32]byte
	_, err := rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:]),err
}
func (g *setupGate) initialize(w http.ResponseWriter,r *http.Request) {
	if !g.canSetup() {
		g.render(w,http.StatusServiceUnavailable,setupView{Message:g.message})
		return
	}
	r.Body = http.MaxBytesReader(w,r.Body,8192)
	if err := r.ParseForm(); err != nil {
		http.Error(w,"invalid setup form",http.StatusBadRequest); return
	}
	if !tokenEqual(r.PostForm.Get("setup_token"),g.token) {
		g.render(w,http.StatusForbidden,setupView{CanSetup:true,Message:"初始化密钥不正确。请在 Render Environment 查看 SETUP_TOKEN。"})
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ready != nil {
		http.NotFound(w,r); return
	}
	fail := func(status int, message string) {
		g.render(w,status,setupView{CanSetup:true,Message:message})
	}
	adminUser := strings.TrimSpace(r.PostForm.Get("admin_username"))
	adminPass := r.PostForm.Get("admin_password")
	if adminPass != r.PostForm.Get("confirm_password") {
		fail(http.StatusBadRequest,"两次管理员密码不一致。"); return
	}
	feverUser := strings.TrimSpace(r.PostForm.Get("fever_username"))
	if feverUser == "" { feverUser = "rss" }
	feverPass := r.PostForm.Get("fever_password")
	if feverPass == "" {
		var err error
		feverPass,err = randomToken()
		if err != nil { fail(500,"无法生成凭证，请重试。"); return }
	}
	rss := strings.TrimSpace(r.PostForm.Get("rss_token"))
	if rss == "" {
		var err error
		rss,err = randomToken()
		if err != nil { fail(500,"无法生成凭证，请重试。"); return }
	}
	cred,err := database.NewCredentials(adminUser,adminPass,feverUser,feverPass,rss)
	if err != nil { fail(400,err.Error()); return }
	handler,err := readyHandler(g.cat,g.db,cred)
	if err != nil { fail(500,"无法初始化服务，请检查配置。"); return }
	ctx,cancel := context.WithTimeout(r.Context(),15*time.Second)
	defer cancel()
	claimed,err := g.db.InitializeCredentials(ctx,cred)
	if err != nil {
		log.Print("Could not persist initial authentication configuration")
		fail(500,"保存初始化信息失败，请检查数据库。"); return
	}
	if !claimed {
		fail(409,"初始化已被完成，请重新部署后进入管理后台。"); return
	}
	g.ready=handler
	log.Print("FeverBridge initialization completed; setup route locked")
	g.render(w,http.StatusOK,setupView{Success:true,AdminUser:adminUser,FeverUser:feverUser,FeverPass:feverPass,RSS:rss})
}

var setupPage = template.Must(template.New("setup").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>FeverBridge · 初始化</title>
<style>
:root{color-scheme:light dark;font-family:system-ui,-apple-system,"Segoe UI",sans-serif}body{margin:0;background:#101b29;color:#eef3fa;line-height:1.55}main{max-width:620px;margin:48px auto;padding:28px;background:#192a3c;border:1px solid #31475d;border-radius:16px}h1{font-size:28px;margin:0 0 8px}h2{font-size:18px;margin:26px 0 10px}p{color:#bfcddd}label{display:block;font-weight:600;margin-top:15px}input{box-sizing:border-box;width:100%;padding:12px;border:1px solid #57708a;background:#101d2b;color:#fff;border-radius:8px;margin-top:5px;font:inherit}button,a.action{display:inline-block;background:#86d5be;color:#112c29;border:none;padding:12px 20px;border-radius:8px;font:inherit;font-weight:700;margin-top:24px;cursor:pointer;text-decoration:none}.message{background:#3a2d23;border:1px solid #7c5c3d;padding:13px;border-radius:8px;color:#ffe1ad}.secret{overflow-wrap:anywhere;display:block;background:#101d2b;padding:12px;border-radius:7px}code{color:#9ce0cb}small{color:#bfcddd}details{margin:24px 0}summary{cursor:pointer;color:#a9e2d2}@media(max-width:700px){main{margin:16px;padding:20px}}
</style></head><body><main>
<h1>FeverBridge 初始化</h1>
{{if .Success}}
<h2>初始化成功</h2><p>管理员账户 <strong>{{.AdminUser}}</strong> 已写入数据库，初始化入口已锁定。请保存以下独立阅读器凭证，它们不会再次显示。</p>
<label>Fever 用户名</label><code class="secret">{{.FeverUser}}</code>
<label>Fever 密码</label><code class="secret">{{.FeverPass}}</code>
<label>私人 RSS Token</label><code class="secret">{{.RSS}}</code>
<p>Fever 服务器路径为 <code>/fever/</code>；RSS 路径为 <code>/rss/你的Token/订阅源ID.xml</code>。</p>
<a class="action" href="/admin/">进入管理后台</a>
{{else}}
<p>创建管理员账号与 RSS 阅读器凭证。订阅源配置将在 PostgreSQL 中保存。</p>
{{if .Message}}<p class="message" role="alert">{{.Message}}</p>{{end}}
{{if .CanSetup}}
<form method="post" action="/setup/" autocomplete="off">
<label for="token">初始化密钥（Render SETUP_TOKEN）</label><input id="token" name="setup_token" type="password" required autocomplete="off">
<h2>管理员</h2>
<label for="admin">管理员用户名</label><input id="admin" name="admin_username" value="admin" required maxlength="64" autocomplete="username">
<label for="password">管理员密码（至少 12 字节）</label><input id="password" name="admin_password" type="password" minlength="12" required autocomplete="new-password">
<label for="confirm">确认密码</label><input id="confirm" name="confirm_password" type="password" minlength="12" required autocomplete="new-password">
<details><summary>自定义 Fever / RSS 凭证（可选）</summary>
<label for="feveruser">Fever 用户名</label><input id="feveruser" name="fever_username" value="rss" maxlength="64">
<label for="feverpass">Fever 密码（留空自动生成）</label><input id="feverpass" name="fever_password" type="password" autocomplete="new-password">
<label for="rss">RSS Token（留空自动生成）</label><input id="rss" name="rss_token" autocomplete="off" placeholder="至少24个字母、数字、下划线或短横线">
</details><small>管理员密码、Fever 和 RSS 认证信息只以不可逆校验值存于数据库。请保存初始化成功页生成的凭证。</small>
<button type="submit">初始化并启动服务</button></form>
{{else}}<h2>等待配置</h2><p>请在 Render 的 Environment 页面设置数据库连接变量，并保存、重新部署。之后刷新本页继续初始化。</p>{{end}}
{{end}}</main></body></html>`))

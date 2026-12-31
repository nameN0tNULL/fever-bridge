package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestDatabaseDSN(t *testing.T) {
	for _, k := range []string{"DATABASE_URL","PGHOST","PGPORT","PGDATABASE","PGUSER","PGPASSWORD","PGSSLMODE"} { t.Setenv(k,"") }
	if dsn,err:=databaseDSN(); dsn!="" || err!=nil { t.Fatalf("empty database configuration: %q %v",dsn,err) }
	t.Setenv("PGHOST","db.example.com")
	if _,err:=databaseDSN(); err==nil { t.Fatal("incomplete configuration accepted") }
	t.Setenv("PGPORT","15432")
	t.Setenv("PGDATABASE","rss")
	t.Setenv("PGUSER","my user")
	t.Setenv("PGPASSWORD","a:@/+#% password")
	dsn,err:=databaseDSN()
	if err!=nil { t.Fatal(err) }
	u,err:=url.Parse(dsn)
	if err!=nil { t.Fatal(err) }
	p,_:=u.User.Password()
	if u.Host!="db.example.com:15432" || u.User.Username()!="my user" || p!="a:@/+#% password" || u.Path!="/rss" || u.Query().Get("sslmode")!="require" { t.Fatal("database URI was not correctly escaped") }
	t.Setenv("DATABASE_URL","postgres://explicit")
	if dsn,err:=databaseDSN(); dsn!="postgres://explicit" || err!=nil { t.Fatal("DATABASE_URL should take precedence") }
}

func TestSetupWaitingForDatabase(t *testing.T) {
	g:=&setupGate{message:"database needed"}
	test:=func(method,path string,code int)*httptest.ResponseRecorder {
		t.Helper()
		r:=httptest.NewRequest(method,path,nil)
		w:=httptest.NewRecorder()
		g.ServeHTTP(w,r)
		if w.Code!=code { t.Fatalf("%s %s = %d, want %d",method,path,w.Code,code) }
		return w
	}
	test("GET","/",303)
	page:=test("GET","/setup/",200)
	if !strings.Contains(page.Body.String(),"database needed") || page.Header().Get("Cache-Control")!="no-store" || strings.Contains(page.Body.String(),"<form") { t.Fatal("unsafe setup page without database") }
	test("POST","/setup/",503)
	test("GET","/admin/",404)
	test("GET","/rss/invalid/go-blog.xml",404)
	h:=test("GET","/healthz",200)
	var payload map[string]any
	if err:=json.Unmarshal(h.Body.Bytes(),&payload);err!=nil||payload["initialized"]!=false||payload["status"]!="setup_required" { t.Fatal("unexpected setup health") }
	g.ready=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){http.NotFound(w,r)})
	test("GET","/setup/",404)
}

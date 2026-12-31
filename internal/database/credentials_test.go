package database

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"os"
	"testing"
	"time"
)

func TestCredentialsVerifiers(t *testing.T) {
	adminPassword,feverPassword,rss:="test-admin-pass-123","test-fever-pass-456","test_private_rss_token_123456789"
	c,err:=NewCredentials("admin",adminPassword,"rss",feverPassword,rss)
	if err!=nil { t.Fatal(err) }
	key:=md5.Sum([]byte("rss:"+feverPassword))
	apiKey:=hex.EncodeToString(key[:])
	if !c.ValidAdmin("admin",adminPassword)||c.ValidAdmin("admin","incorrect")||c.ValidAdmin("other",adminPassword) { t.Fatal("administrator verification failed") }
	if !c.ValidFever(apiKey)||c.ValidFever("incorrect")||!c.ValidRSS(rss)||c.ValidRSS("incorrect") { t.Fatal("reader verification failed") }
	if c.AdminHash==adminPassword||c.FeverHash==apiKey||c.RSSHash==rss {t.Fatal("plaintext credential persisted")}
	if _,err:=NewCredentials("admin","short","rss",feverPassword,rss); err==nil {t.Fatal("weak admin password accepted")}
	if _,err:=NewCredentials("admin",adminPassword,"rss",adminPassword,rss); err==nil {t.Fatal("shared password accepted")}
}

func TestInitializeCredentialsOnce(t *testing.T) {
	dsn:=os.Getenv("TEST_DATABASE_URL")
	if dsn=="" { t.Skip("TEST_DATABASE_URL is not configured") }
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second)
	defer cancel()
	s,err:=Open(ctx,dsn)
	if err!=nil {t.Fatal(err)}
	defer s.Close()
	if _,err:=s.db.ExecContext(ctx,"DELETE FROM feverbridge_credentials");err!=nil {t.Fatal(err)}
	defer s.db.ExecContext(context.Background(),"DELETE FROM feverbridge_credentials")
	empty,err:=s.LoadCredentials(ctx)
	if err!=nil||empty!=nil {t.Fatal("expected uninitialized state")}
	c,err:=NewCredentials("admin","test-admin-pass-123","rss","test-fever-pass-456","test_private_rss_token_123456789")
	if err!=nil {t.Fatal(err)}
	ok,err:=s.InitializeCredentials(ctx,c)
	if err!=nil||!ok {t.Fatal("first initialization failed",err)}
	ok,err=s.InitializeCredentials(ctx,c)
	if err!=nil||ok {t.Fatal("second initialization was accepted",err)}
	loaded,err:=s.LoadCredentials(ctx)
	if err!=nil||loaded==nil||!loaded.ValidAdmin("admin","test-admin-pass-123") {t.Fatal("persisted credentials not usable",err)}
}

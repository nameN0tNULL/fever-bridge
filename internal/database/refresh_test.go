package database

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

func TestRefreshCheckpointsPostgres(t *testing.T){
	dsn:=os.Getenv("TEST_DATABASE_URL")
	if dsn==""{t.Skip("TEST_DATABASE_URL not configured")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	s,err:=Open(ctx,dsn);if err!=nil{t.Fatal(err)};defer s.Close()
	id:="test-refresh-checkpoint"
	if _,err:=s.db.ExecContext(ctx,`INSERT INTO sources(id,title,url) VALUES($1,'test','https://example.com/feed') ON CONFLICT(id) DO NOTHING`,id);err!=nil{t.Fatal(err)}
	defer s.db.ExecContext(context.Background(),`DELETE FROM sources WHERE id=$1`,id)
	ready:=feed.Item{ID:1,Title:"translated",Content:"<p>完整译文</p>"}
	work:=SourceWork{Title:"test",Items:map[int64]WorkArticle{1:{Raw:feed.Item{ID:1},RawHash:"new",Ready:&ready,ReadyHash:"previous",SeenAt:time.Now()}}}
	if err:=s.SaveSourceWork(ctx,id,"test-key",work);err!=nil{t.Fatal(err)}
	got,err:=s.LoadSourceWork(ctx,id,"test-key")
	if err!=nil||got.Items[1].Ready==nil||got.Items[1].Ready.Content!=ready.Content{t.Fatal("checkpoint failed",err)}
	p,err:=s.ListRefreshProgress(ctx);if err!=nil||p[id].Ready!=1||p[id].Pending!=1{t.Fatal("progress incorrect",err)}
	key:=strings.Repeat("a",64)
	defer s.db.ExecContext(context.Background(),`DELETE FROM translation_chunks WHERE cache_key=$1`,key)
	if err:=s.SaveTranslationChunks(ctx,map[string]string{key:"译文"});err!=nil{t.Fatal(err)}
	chunks,err:=s.LoadTranslationChunks(ctx,[]string{key});if err!=nil||chunks[key]!="译文"{t.Fatal("chunk cache failed",err)}
}

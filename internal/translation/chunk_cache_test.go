package translation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

type fakeChunkCache struct{mu sync.Mutex;values map[string]string}
func(c *fakeChunkCache)LoadTranslationChunks(_ context.Context,keys []string)(map[string]string,error){
	c.mu.Lock();defer c.mu.Unlock();out:=map[string]string{};for _,k:=range keys{if v:=c.values[k];v!=""{out[k]=v}};return out,nil
}
func(c *fakeChunkCache)SaveTranslationChunks(_ context.Context,values map[string]string)error{
	c.mu.Lock();defer c.mu.Unlock();for k,v:=range values{c.values[k]=v};return nil
}
func TestGeminiChunkCacheSurvivesClientReplacement(t *testing.T){
	cache:=&fakeChunkCache{values:map[string]string{}}
	var calls atomic.Int32
	ts:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){calls.Add(1);writeTranslations(t,w,decodeTasks(t,r))}));defer ts.Close()
	a:=&Gemini{APIKey:"test",Model:"test-model",Endpoint:ts.URL,HTTP:ts.Client(),Cache:cache}
	docs:=[]BatchDocument{{ID:"one",HTML:"<p>This article is unchanged and should not spend tokens again.</p>"}}
	if _,err:=a.TranslateBatchHTML(context.Background(),docs,"en","zh-CN");err!=nil{t.Fatal(err)}
	b:=&Gemini{APIKey:"test",Model:"test-model",Endpoint:ts.URL,HTTP:ts.Client(),Cache:cache}
	docs[0].ID="different-id"
	if out,err:=b.TranslateBatchHTML(context.Background(),docs,"en","zh-CN");err!=nil||out["different-id"]==""{t.Fatal("cached translation unavailable",err)}
	if calls.Load()!=1{t.Fatalf("expected one provider call, got %d",calls.Load())}
	docs[0].HTML="This article has a changed body and needs a new translation."
	if _,err:=b.TranslateBatchHTML(context.Background(),docs,"en","zh-CN");err!=nil{t.Fatal(err)}
	if calls.Load()!=2{t.Fatal("changed article not translated")}
}

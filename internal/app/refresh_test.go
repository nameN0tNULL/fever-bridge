package app

import (
	"testing"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/database"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

func TestMergeWorkPreservesReadyVersionAndQueuesChangedArticle(t *testing.T){
	now:=time.Now()
	first:=feed.Item{ID:1,Title:"first",Content:"original",Published:now}
	work:=database.SourceWork{}
	mergeWork(&work,feed.Parsed{Items:[]feed.Item{first}},now)
	a:=work.Items[1];ready:=first;ready.Content="translated complete";a.Ready=&ready;a.ReadyHash=a.RawHash;work.Items[1]=a
	mergeWork(&work,feed.Parsed{Items:[]feed.Item{first}},now.Add(time.Minute))
	a=work.Items[1];if a.ReadyHash!=a.RawHash{t.Fatal("unchanged article was queued again")}
	first.Content="changed"
	mergeWork(&work,feed.Parsed{Items:[]feed.Item{first,{ID:2,Title:"other"}}},now.Add(2*time.Minute))
	a=work.Items[1];if a.ReadyHash==a.RawHash{t.Fatal("changed article not queued")}
	published:=publishedWork(work);if len(published.Items)!=1||published.Items[0].Content!="translated complete"{t.Fatal("previous complete result lost")}
	trimWork(&work,now.Add(8*24*time.Hour));if len(work.Items)!=0{t.Fatal("retention failed")}
}

func TestRefreshBackoffBounded(t *testing.T){
	if backoff(2)<=backoff(1)||backoff(20)>30*time.Minute{t.Fatal("invalid backoff")}
}

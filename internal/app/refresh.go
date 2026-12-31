package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/database"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/translation"
)

const refreshRetention = 7*24*time.Hour
const maxWorkArticles = 120
const maxWorkBytes = 10<<20
const maxArticleBytes = 512<<10

func sourceRefreshInterval(src config.Source) time.Duration {
	switch src.ID {
	case "go-blog":return time.Hour
	case "cn-nytimes","reuters-china","zaobao":return 30*time.Minute
	default:return 15*time.Minute
	}
}

// A timer keeps an awake service fresh. A sleeping free Render instance must
// be awakened by a real external refresh request, not by this timer.
func (s *Server) StartRefreshScheduler() {
	s.refreshOnce.Do(func(){
		go func(){
			if s.db!=nil&&s.db.Enabled(){ctx,cancel:=context.WithTimeout(context.Background(),10*time.Second);_ = s.db.PruneRefreshCache(ctx);cancel()}
			s.refreshDue()
			ticker:=time.NewTicker(time.Minute)
			defer ticker.Stop()
			lastPrune:=time.Now()
			for range ticker.C{
				s.refreshDue()
				if time.Since(lastPrune)>=time.Hour&&s.db!=nil&&s.db.Enabled(){
					ctx,cancel:=context.WithTimeout(context.Background(),10*time.Second)
					if err:=s.db.PruneRefreshCache(ctx);err!=nil{log.Print("refresh cache prune failed")}
					cancel()
					lastPrune=time.Now()
				}
			}
		}()
	})
}

func (s *Server) refreshDue(){
	cfg:=s.catalog.Config()
	keys:=map[string]bool{}
	for _,src:=range cfg.Sources{keys[sourceJobKey(src)]=true;s.processedSource(context.Background(),src)}
	s.jobs.prune(keys)
}

func (s *Server) refreshEndpoint(w http.ResponseWriter,r *http.Request){
	if r.Method!=http.MethodPost{w.Header().Set("Allow","POST");http.Error(w,"method not allowed",405);return}
	token:=strings.TrimSpace(os.Getenv("REFRESH_TOKEN"))
	if len(token)<24||!secureEq(r.Header.Get("Authorization"),"Bearer "+token){http.NotFound(w,r);return}
	s.refreshDue()
	w.Header().Set("Content-Type","application/json")
	w.Header().Set("Cache-Control","no-store")
	w.WriteHeader(http.StatusAccepted)
	_,_=w.Write([]byte(`{"status":"refresh_scheduled"}`))
}

func rawArticleHash(it feed.Item) string {
	// Do not include transient fetch time. A changed title, body or URL
	// gets its own new version; previous published content remains usable.
	raw,_:=json.Marshal(struct{Title,URL,Content,FullTextState string}{it.Title,it.URL,it.Content,it.FullTextState})
	sum:=sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func mergeWork(work *database.SourceWork, parsed feed.Parsed, now time.Time){
	if work.Items==nil{work.Items=map[int64]database.WorkArticle{}}
	work.Title=parsed.Title;work.SiteURL=parsed.SiteURL
	for _,it:=range parsed.Items{
		hash:=rawArticleHash(it)
		a:=work.Items[it.ID]
		a.SeenAt=now
		if a.RawHash!=hash{
			a.RawHash=hash
			// Bound pathological input without pretending a truncated article
			// is complete. Keep its metadata pending for diagnosis/retry.
			if len(it.Content)>maxArticleBytes{it.Content="";it.FullTextState="oversize"}
			a.Raw=it
		}
		work.Items[it.ID]=a
	}
	trimWork(work,now)
}

func trimWork(work *database.SourceWork, now time.Time){
	ids:=make([]int64,0,len(work.Items))
	for id,a:=range work.Items{
		if a.SeenAt.Before(now.Add(-refreshRetention)){delete(work.Items,id);continue}
		ids=append(ids,id)
	}
	sort.Slice(ids,func(i,j int)bool{return ids[i]>ids[j]})
	size:=0
	for i,id:=range ids{
		a:=work.Items[id];raw,_:=json.Marshal(a)
		if i>=maxWorkArticles||size+len(raw)>maxWorkBytes {delete(work.Items,id);continue}
		size+=len(raw)
	}
}

func publishedWork(work database.SourceWork) feed.Parsed {
	p:=feed.Parsed{Title:work.Title,SiteURL:work.SiteURL}
	for _,a:=range work.Items{if a.Ready!=nil{p.Items=append(p.Items,*a.Ready)}}
	sort.Slice(p.Items,func(i,j int)bool{return p.Items[i].ID<p.Items[j].ID})
	return p
}

// persist input before translation. Store pending input and last good
// article independently, so a failed article never blocks successful ones.
func (s *Server) refreshSource(ctx context.Context, src config.Source, key string)(feed.Parsed,error){
	if s.db==nil||!s.db.Enabled(){return s.buildProcessedSource(ctx,src)}
	work,err:=s.db.LoadSourceWork(ctx,src.ID,key)
	if err!=nil{return feed.Parsed{},fmt.Errorf("load refresh checkpoint: %w",err)}
	now:=time.Now().UTC()
	trimWork(&work,now)
	old:=publishedWork(work)
	if len(old.Items)>0{s.jobs.seedReady(key,old)}
	parsed,fetchErr:=s.loadSource(ctx,src)
	if fetchErr==nil{mergeWork(&work,parsed,now)}
	if err:=s.db.SaveSourceWork(ctx,src.ID,key,work);err!=nil{return old,fmt.Errorf("save refresh input: %w",err)}
	pending:=make([]feed.Item,0)
	for _,a:=range work.Items{
		if a.Ready==nil||a.ReadyHash!=a.RawHash{pending=append(pending,a.Raw)}
	}
	sort.Slice(pending,func(i,j int)bool{return pending[i].ID<pending[j].ID})
	// Generic full-text extraction is applied only to new or modified items.
	if src.FullText&&src.Plugin==""{
		pending=s.fillFullText(ctx,src,pending)
	}
	eligible:=make([]feed.Item,0,len(pending))
	for _,it:=range pending{
		if it.FullTextState=="oversize" {continue}
		if src.FullText&&it.FullTextState!="ready"&&it.FullTextState!="source_only"{continue}
		eligible=append(eligible,it)
	}
	completed:=eligible
	var translateErr error
	if src.Bilingual{completed,translateErr=s.translateReadyArticles(ctx,eligible)}
	for _,it:=range completed{
		a,ok:=work.Items[it.ID];if !ok{continue}
		if len(it.Content)>maxArticleBytes*2{continue}
		copy:=it;a.Ready=&copy;a.ReadyHash=a.RawHash;work.Items[it.ID]=a
	}
	trimWork(&work,now)
	// Do not lose successful work when the source job deadline has passed.
	saveCtx,cancel:=context.WithTimeout(context.WithoutCancel(ctx),15*time.Second)
	defer cancel()
	if err:=s.db.SaveSourceWork(saveCtx,src.ID,key,work);err!=nil{return old,fmt.Errorf("save refreshed articles: %w",err)}
	result:=publishedWork(work)
	pendingCount:=0
	for _,a:=range work.Items{if a.Ready==nil||a.ReadyHash!=a.RawHash{pendingCount++}}
	if err:=s.db.SaveProcessedSource(saveCtx,src,result,time.Now().Add(sourceRefreshInterval(src)));err!=nil{return result,fmt.Errorf("save article index: %w",err)}
	if pendingCount>0{translateErr=errors.Join(translateErr,fmt.Errorf("%d article(s) pending full text or translation",pendingCount))}
	if fetchErr!=nil||translateErr!=nil{return result,errors.Join(fetchErr,translateErr)}
	return result,nil
}

func (s *Server) translateReadyArticles(ctx context.Context,items []feed.Item)([]feed.Item,error){
	docs:=make([]translation.BatchDocument,0,len(items)*2)
	bodyIDs:=map[int64]string{};titleIDs:=map[int64]string{}
	for _,it:=range items{
		if translation.NeedsChineseTranslation(it.Content){
			id:=fmt.Sprintf("%d-body",it.ID);bodyIDs[it.ID]=id;docs=append(docs,translation.BatchDocument{ID:id,HTML:it.Content})
		}
		if translation.NeedsChineseTranslation(html.EscapeString(it.Title)){
			id:=fmt.Sprintf("%d-title",it.ID);titleIDs[it.ID]=id;docs=append(docs,translation.BatchDocument{ID:id,HTML:html.EscapeString(it.Title)})
		}
	}
	got:=map[string]string{}
	var callErr error
	if len(docs)>0 {
		if s.gemini!=nil{m,e:=s.gemini.TranslateBatchHTML(ctx,docs,"en","zh-CN");callErr=e;for k,v:=range m{got[k]=v}
		}else{callErr=fmt.Errorf("Gemini API key is not configured")}
		missing:=make([]translation.BatchDocument,0)
		for _,d:=range docs{if strings.TrimSpace(got[d.ID])==""{missing=append(missing,d)}}
		for k,v:=range s.translateFallback(ctx,missing){got[k]=v}
	}
	out:=make([]feed.Item,0,len(items))
	for _,it:=range items{
		bodyID,titleID:=bodyIDs[it.ID],titleIDs[it.ID]
		if bodyID!=""&&strings.TrimSpace(got[bodyID])==""{continue}
		if titleID!=""&&strings.TrimSpace(got[titleID])==""{continue}
		if bodyID!=""{it.Content=translation.BilingualHTML(got[bodyID],it.Content)}
		if titleID!=""{if title:=translation.PlainTextHTML(got[titleID]);title!=""{it.Title=title+" | "+it.Title}else{continue}}
		out=append(out,it)
	}
	if len(out)!=len(items){return out,errors.Join(callErr,fmt.Errorf("%d/%d article(s) lack a complete translation",len(items)-len(out),len(items)))}
	return out,nil
}

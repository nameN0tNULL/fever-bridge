package app

import (
	"context"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/fulltext"
	"github.com/nameN0tNULL/fever-bridge/internal/translation"
)

const (
	processedSourceTTL = 10 * time.Minute
	jobRetryDelay      = 2 * time.Minute
	jobTimeout         = 12 * time.Minute
	fullTextWorkers    = 6
	fallbackWorkers    = 3
)

type sourceJobState string

const (
	jobIdle       sourceJobState = "idle"
	jobProcessing sourceJobState = "processing"
	jobReady      sourceJobState = "ready"
	jobFailed     sourceJobState = "failed"
)

type sourceJob struct {
	state      sourceJobState
	parsed     feed.Parsed
	hasReady   bool
	readyUntil time.Time
	retryAt    time.Time
	lastErr    string
	failures int
	restored bool
}

type sourceJobView struct {
	Parsed  feed.Parsed
	Ready   bool
	State   sourceJobState
	LastErr string
}

type sourceJobs struct {
	mu   sync.Mutex
	jobs map[string]*sourceJob
	slots chan struct{}
}

func newSourceJobs() *sourceJobs {
	return &sourceJobs{jobs: map[string]*sourceJob{},slots:make(chan struct{},2)}
}

// getOrStart implements stale-while-revalidate. The first request starts a
// detached background job and gets a processing response. Once a source has a
// ready result, readers keep receiving the last ready value while an expired
// value refreshes in the background.
func (j *sourceJobs) getOrStart(key string, runner func(context.Context) (feed.Parsed, error)) sourceJobView {
	return j.getOrStartTTL(key,processedSourceTTL,runner)
}

func (j *sourceJobs) getOrStartTTL(key string,ttl time.Duration, runner func(context.Context) (feed.Parsed, error)) sourceJobView {
	now := time.Now()
	j.mu.Lock()
	entry := j.jobs[key]
	if entry == nil {
		entry = &sourceJob{state: jobIdle}
		j.jobs[key] = entry
	}

	if entry.hasReady {
		view := sourceJobView{Parsed: cloneParsed(entry.parsed), Ready: true, State: entry.state, LastErr: entry.lastErr}
		if now.Before(entry.readyUntil) || entry.state == jobProcessing {
			j.mu.Unlock()
			return view
		}
		entry.state = jobProcessing
		j.mu.Unlock()
		go j.run(key,ttl, runner)
		return view
	}

	if entry.state == jobProcessing {
		view := sourceJobView{Ready: false, State: entry.state, LastErr: entry.lastErr}
		j.mu.Unlock()
		return view
	}
	if entry.state == jobFailed && now.Before(entry.retryAt) {
		view := sourceJobView{Ready: false, State: entry.state, LastErr: entry.lastErr}
		j.mu.Unlock()
		return view
	}

	entry.state = jobProcessing
	view := sourceJobView{Ready: false, State: jobProcessing, LastErr: entry.lastErr}
	j.mu.Unlock()
	go j.run(key,ttl, runner)
	return view
}

func (j *sourceJobs) run(key string,ttl time.Duration, runner func(context.Context) (feed.Parsed, error)) {
	if j.slots!=nil{j.slots<-struct{}{};defer func(){<-j.slots}()}
	ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
	defer cancel()
	parsed, err := runner(ctx)
	now := time.Now()

	j.mu.Lock()
	defer j.mu.Unlock()
	entry := j.jobs[key]
	if entry == nil {
		entry = &sourceJob{}
		j.jobs[key] = entry
	}
	if err != nil {
		entry.failures++
		entry.lastErr = safeJobError(err.Error())
		// Partial progress is publishable; on a total failure keep prior data.
		if len(parsed.Items)>0{entry.parsed=cloneParsed(parsed);entry.hasReady=true}
		entry.state=jobFailed
		entry.retryAt=now.Add(backoff(entry.failures))
		entry.readyUntil=entry.retryAt
		return
	}
	entry.failures=0
	entry.parsed = cloneParsed(parsed)
	entry.hasReady = true
	entry.state = jobReady
	entry.readyUntil = now.Add(ttl)
	entry.retryAt = time.Time{}
	entry.lastErr = ""
}

func backoff(failures int)time.Duration{
	d:=jobRetryDelay
	for i:=1;i<failures&&d<30*time.Minute;i++{d*=2}
	if d>30*time.Minute{return 30*time.Minute};return d
}

func (j *sourceJobs) retryDelay(key string)time.Duration{
	j.mu.Lock();defer j.mu.Unlock();if e:=j.jobs[key];e!=nil{return backoff(e.failures+1)};return jobRetryDelay
}

func (j *sourceJobs) beginRestore(key string)bool{
	j.mu.Lock();defer j.mu.Unlock()
	e:=j.jobs[key];if e==nil{e=&sourceJob{state:jobIdle};j.jobs[key]=e}
	if e.restored{return false};e.restored=true;return true
}

func (j *sourceJobs) seedReady(key string,p feed.Parsed){
	if len(p.Items)==0{return}
	j.mu.Lock();defer j.mu.Unlock()
	e:=j.jobs[key];if e!=nil&&!e.hasReady{e.parsed=cloneParsed(p);e.hasReady=true}
}

func (j *sourceJobs) prune(active map[string]bool){
	j.mu.Lock();defer j.mu.Unlock()
	for key,e:=range j.jobs{if !active[key]&&e.state!=jobProcessing{delete(j.jobs,key)}}
}

func cloneParsed(in feed.Parsed) feed.Parsed {
	out := in
	out.Items = append([]feed.Item(nil), in.Items...)
	return out
}

func sourceJobKey(src config.Source) string {
	fingerprint := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%t\x00%t", src.ID, src.URL, src.Plugin, src.FullTextPlugin, src.Selector, src.FullText, src.Bilingual)
	sum := sha256.Sum256([]byte(fingerprint))
	return src.ID + ":" + fmt.Sprintf("%x", sum[:8])
}

func selectedFulltextPlugin(src config.Source) string {
	if id := strings.TrimSpace(src.FullTextPlugin); id != "" {
		return id
	}
	return fulltext.DefaultPluginID()
}

func (s *Server) processedSource(ctx context.Context, src config.Source) sourceJobView {
	// Restore the last published snapshot before doing any upstream work.
	key:=sourceJobKey(src)
	if s.db!=nil&&s.db.Enabled()&&s.jobs.beginRestore(key){
		readCtx,cancel:=context.WithTimeout(ctx,3*time.Second)
		work,err:=s.db.LoadSourceWork(readCtx,src.ID,key)
		cancel()
		if err==nil{trimWork(&work,time.Now());s.jobs.seedReady(key,publishedWork(work))}
	}
	return s.jobs.getOrStartTTL(key,sourceRefreshInterval(src),func(jobCtx context.Context)(feed.Parsed,error){
		if s.db!=nil&&s.db.Enabled(){
			persistCtx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
			_ = s.db.MarkProcessing(persistCtx,src.ID)
			cancel()
		}
		p,err:=s.refreshSource(jobCtx,src,key)
		if err!=nil {
			if s.db!=nil&&s.db.Enabled(){
				persistCtx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
				_ = s.db.MarkFailed(persistCtx,src.ID,safeJobError(err.Error()),s.jobs.retryDelay(key))
				cancel()
			}
			log.Printf("refresh %s incomplete: %s",src.ID,safeJobError(err.Error()))
		}else{log.Printf("refresh %s ready: %d article(s)",src.ID,len(p.Items))}
		return p,err
	})
}

func (s *Server) buildProcessedSource(ctx context.Context, src config.Source) (feed.Parsed, error) {
	parsed, err := s.loadSource(ctx, src)
	if err != nil {
		return feed.Parsed{}, err
	}
	if src.FullText && src.Plugin == "" {
		parsed.Items = s.fillFullText(ctx, src, parsed.Items)
	}
	if src.Bilingual {
		if err := s.translateBatch(ctx, parsed.Items); err != nil {
			return feed.Parsed{}, err
		}
	}
	return parsed, nil
}

func (s *Server) fillFullText(ctx context.Context, src config.Source, items []feed.Item) []feed.Item {
	out := append([]feed.Item(nil), items...)
	if len(items) == 0 {
		return out
	}
	pluginID := selectedFulltextPlugin(src)
	type result struct {
		index int
		item  feed.Item
	}
	jobs := make(chan int)
	results := make(chan result, len(items))
	workers := fullTextWorkers
	if len(items) < workers {
		workers = len(items)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				it := items[index]
				if it.FullTextState=="oversize"{results<-result{index:index,item:it};continue}
				it.FullTextState="failed"
				if strings.TrimSpace(it.URL) != "" {
					if data, finalURL, err := s.cachedGet(ctx, it.URL); err == nil {
						if body, extractErr := fulltext.ExtractWith(pluginID, data, finalURL, src.Selector); extractErr == nil && strings.TrimSpace(body) != "" {
							it.Content = strings.TrimSpace(body)
								it.FullTextState="ready"
						}
						if finalURL != "" {
							it.URL = finalURL
						}
					}
				}
				results <- result{index: index, item: it}
			}
		}()
	}
	go func() {
		for i := range items {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()
	for r := range results {
		out[r.index] = r.item
	}
	return out
}

func (s *Server) translateBatch(ctx context.Context, items []feed.Item) error {
	docs := make([]translation.BatchDocument, 0, len(items))
	indexes := map[string]int{}
	for i, it := range items {
		if strings.TrimSpace(it.Content) == "" || !translation.LooksEnglishHTML(it.Content) {
			continue
		}
		id := fmt.Sprintf("%d-%d", it.ID, i)
		docs = append(docs, translation.BatchDocument{ID: id, HTML: it.Content})
		indexes[id] = i
	}
	if len(docs) == 0 {
		return nil
	}

	translated := map[string]string{}
	var geminiErr error
	if s.gemini != nil {
		var got map[string]string
		got, geminiErr = translation.TranslateAggregatedBatchHTML(ctx, s.gemini, docs, "en", "zh-CN")
		for id, text := range got {
			translated[id] = text
		}
	} else {
		geminiErr = fmt.Errorf("Gemini API key is not configured")
	}

	missing := make([]translation.BatchDocument, 0)
	for _, doc := range docs {
		if strings.TrimSpace(translated[doc.ID]) == "" {
			missing = append(missing, doc)
		}
	}
	if len(missing) > 0 && s.translator != nil {
		fallback := s.translateFallback(ctx, missing)
		for id, text := range fallback {
			translated[id] = text
		}
	}

	var stillMissing []string
	for _, doc := range docs {
		text := strings.TrimSpace(translated[doc.ID])
		if text == "" {
			stillMissing = append(stillMissing, doc.ID)
			continue
		}
		i := indexes[doc.ID]
		items[i].Content = translation.BilingualHTML(text, items[i].Content)
	}
	if len(stillMissing) > 0 {
		if geminiErr != nil {
			return fmt.Errorf("translation batch incomplete (%d/%d missing); Gemini: %w", len(stillMissing), len(docs), geminiErr)
		}
		return fmt.Errorf("translation batch incomplete: %d/%d document(s) missing", len(stillMissing), len(docs))
	}
	return nil
}

func (s *Server) translateFallback(ctx context.Context, docs []translation.BatchDocument) map[string]string {
	out := map[string]string{}
	if s.translator == nil || len(docs) == 0 {
		return out
	}
	type result struct {
		id   string
		text string
	}
	jobs := make(chan translation.BatchDocument)
	results := make(chan result, len(docs))
	workers := fallbackWorkers
	if len(docs) < workers {
		workers = len(docs)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for doc := range jobs {
				text, err := s.translator.TranslateHTML(ctx, doc.HTML, "en", "zh-CN")
				if err == nil && strings.TrimSpace(text) != "" {
					results <- result{id: doc.ID, text: text}
				}
			}
		}()
	}
	go func() {
		for _, doc := range docs {
			jobs <- doc
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()
	for r := range results {
		out[r.id] = r.text
	}
	return out
}

var sensitiveURL = regexp.MustCompile(`(?i)(https?|postgres(ql)?|mysql|redis|mongodb(\+srv)?)://[^\s<>"']+`)
var sensitiveBearer = regexp.MustCompile(`(?i)\bBearer[ \t]+[A-Za-z0-9._~+/=-]+`)

func safeJobError(value string) string {
	// Keep diagnostics useful but never propagate URL credentials, bearer
	// headers, or configured secret values into logs or persisted job errors.
	for _, name := range []string{
		"DATABASE_URL", "PGPASSWORD", "ADMIN_PASSWORD", "FEVER_PASSWORD",
		"RSS_TOKEN", "REFRESH_TOKEN", "SETUP_TOKEN", "GITHUB_TOKEN",
		"GEMINI_API_KEY", "AZURE_TRANSLATOR_KEY", "TRANSLATION_WEBHOOK_TOKEN",
	} {
		if secret := os.Getenv(name); secret != "" {
			value = strings.ReplaceAll(value, secret, "[redacted]")
			value = strings.ReplaceAll(value, url.QueryEscape(secret), "[redacted]")
			value = strings.ReplaceAll(value, url.PathEscape(secret), "[redacted]")
		}
	}
	value = sensitiveURL.ReplaceAllString(value, "[URL redacted]")
	value = sensitiveBearer.ReplaceAllString(value, "Bearer [redacted]")
	value = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(value, "\r", " "), "\n", " "))
	const maxRunes = 600
	runes := []rune(value)
	if len(runes) > maxRunes {
		value = string(runes[:maxRunes]) + "…"
	}
	return value
}

func (s *Server) writeProcessingRSS(w http.ResponseWriter, src config.Source, view sourceJobView) {
	type item struct {
		Title       string `xml:"title"`
		GUID        string `xml:"guid"`
		PubDate     string `xml:"pubDate"`
		Description string `xml:"description"`
	}
	type channel struct {
		Title       string `xml:"title"`
		Link        string `xml:"link"`
		Description string `xml:"description"`
		Items       []item `xml:"item"`
	}
	type rss struct {
		XMLName xml.Name `xml:"rss"`
		Version string   `xml:"version,attr"`
		Channel channel  `xml:"channel"`
	}

	channelTitle := src.Title + " · 加工中"
	itemTitle := "FeverBridge 正在加工"
	guid := "feverbridge-processing:" + src.ID
	status := "正在抓取并加工全文，请稍后刷新。"
	if src.Bilingual {
		status = "正在抓取全文并生成中文翻译，请稍后刷新。"
	}
	retryAfter := "15"
	if view.State == jobFailed {
		channelTitle = src.Title + " · 加工失败，等待重试"
		itemTitle = "FeverBridge 加工失败"
		guid = "feverbridge-failed:" + src.ID
		retryAfter = "20"
		status = "上一次加工未完成，FeverBridge 会自动重试。"
		if detail := safeJobError(view.LastErr); detail != "" {
			status += " 错误：" + detail
		}
	}

	doc := rss{Version: "2.0", Channel: channel{
		Title:       channelTitle,
		Link:        src.URL,
		Description: "FeverBridge asynchronous full-text and translation job",
		Items: []item{{
			Title:       itemTitle,
			GUID:        guid,
			PubDate:     time.Now().UTC().Format(time.RFC1123Z),
			Description: `<p>` + status + `</p><p>完成后同一个 RSS 地址会自动返回加工后的内容。</p>`,
		}},
	}}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", retryAfter)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(doc)
}

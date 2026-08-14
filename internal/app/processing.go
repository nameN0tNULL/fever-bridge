package app

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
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
	jobRetryDelay      = 20 * time.Second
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
}

func newSourceJobs() *sourceJobs {
	return &sourceJobs{jobs: map[string]*sourceJob{}}
}

func (j *sourceJobs) has(key string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, ok := j.jobs[key]
	return ok
}

func (j *sourceJobs) seed(key string, entry sourceJob) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, exists := j.jobs[key]; exists {
		return
	}
	copy := entry
	copy.parsed = cloneParsed(entry.parsed)
	j.jobs[key] = &copy
}

// getOrStart implements stale-while-revalidate. The first request starts a
// detached background job and gets a processing response. Once a source has a
// ready result, readers keep receiving the last ready value while an expired
// value refreshes in the background.
func (j *sourceJobs) getOrStart(key string, runner func(context.Context) (feed.Parsed, error)) sourceJobView {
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
		go j.run(key, runner)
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
	go j.run(key, runner)
	return view
}

func (j *sourceJobs) run(key string, runner func(context.Context) (feed.Parsed, error)) {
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
		entry.lastErr = err.Error()
		if entry.hasReady {
			// Keep a stale successful result visible and retry refresh soon.
			entry.state = jobReady
			entry.readyUntil = now.Add(jobRetryDelay)
			return
		}
		entry.state = jobFailed
		entry.retryAt = now.Add(jobRetryDelay)
		return
	}
	entry.parsed = cloneParsed(parsed)
	entry.hasReady = true
	entry.state = jobReady
	entry.readyUntil = now.Add(processedSourceTTL)
	entry.retryAt = time.Time{}
	entry.lastErr = ""
}

func cloneParsed(in feed.Parsed) feed.Parsed {
	out := in
	out.Items = append([]feed.Item(nil), in.Items...)
	return out
}

func (s *Server) processedSource(ctx context.Context, src config.Source) sourceJobView {
	if s.jobs == nil {
		s.jobs = newSourceJobs()
	}
	// Restore the last durable result into the fast in-memory scheduler once per
	// process. PostgreSQL is authoritative across Render restarts; memory only
	// coordinates goroutines within the current process.
	if s.db != nil && s.db.Enabled() && !s.jobs.has(src.ID) {
		if snap, err := s.db.LoadProcessedSource(ctx, src.ID); err == nil && snap.State != "" {
			state := sourceJobState(snap.State)
			switch state {
			case jobIdle, jobProcessing, jobReady, jobFailed:
			default:
				state = jobIdle
			}
			if snap.Parsed.Title == "" {
				snap.Parsed.Title = src.Title
			}
			s.jobs.seed(src.ID, sourceJob{
				state: state, parsed: snap.Parsed, hasReady: snap.HasReady,
				readyUntil: snap.ReadyUntil, retryAt: snap.RetryAt, lastErr: snap.LastError,
			})
		}
	}
	return s.jobs.getOrStart(src.ID, func(jobCtx context.Context) (feed.Parsed, error) {
		if s.db != nil && s.db.Enabled() {
			persistCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = s.db.MarkProcessing(persistCtx, src.ID)
			cancel()
		}

		parsed, err := s.buildProcessedSource(jobCtx, src)
		if err != nil {
			s.persistJobFailure(src.ID, err)
			return feed.Parsed{}, err
		}
		if s.db != nil && s.db.Enabled() {
			persistCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			err = s.db.SaveProcessedSource(persistCtx, src, parsed, time.Now().UTC().Add(processedSourceTTL))
			cancel()
			if err != nil {
				err = fmt.Errorf("persist processed source: %w", err)
				s.persistJobFailure(src.ID, err)
				return feed.Parsed{}, err
			}
		}
		return parsed, nil
	})
}

func (s *Server) persistJobFailure(sourceID string, err error) {
	if s.db == nil || !s.db.Enabled() || err == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = s.db.MarkFailed(ctx, sourceID, err.Error(), jobRetryDelay)
	cancel()
}

func (s *Server) buildProcessedSource(ctx context.Context, src config.Source) (feed.Parsed, error) {
	parsed, err := s.loadSource(ctx, src)
	if err != nil {
		return feed.Parsed{}, err
	}
	if src.FullText && src.Plugin == "" {
		parsed.Items = s.fillFullText(ctx, parsed.Items)
	}
	if src.Bilingual {
		if err := s.translateBatch(ctx, parsed.Items); err != nil {
			return feed.Parsed{}, err
		}
	}
	return parsed, nil
}

func (s *Server) fillFullText(ctx context.Context, items []feed.Item) []feed.Item {
	out := append([]feed.Item(nil), items...)
	if len(items) == 0 {
		return out
	}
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
				if strings.TrimSpace(it.URL) != "" {
					if data, finalURL, err := s.cachedGet(ctx, it.URL); err == nil {
						if body := strings.TrimSpace(fulltext.Extract(data, finalURL)); body != "" {
							it.Content = body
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

func safeJobError(value string) string {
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
			Description: `<p>` + status + `</p><p>完成后同一个 RSS 地址会自动返回持久化后的加工内容。</p>`,
		}},
	}}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", retryAfter)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(doc)
}

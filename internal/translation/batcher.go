package translation

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultAggregationWindow = 2 * time.Second
	geminiDocumentWorkers    = 3
)

var coordinatorByGemini sync.Map

type batchRequest struct {
	ctx        context.Context
	docs       []BatchDocument
	sourceLang string
	targetLang string
	response   chan batchResponse
}

type batchResponse struct {
	translations map[string]string
	err          error
}

// BatchCoordinator merges source-level translation jobs arriving within a
// short window. This keeps multiple simultaneous RSS/Fever refreshes from
// immediately producing one Gemini request stream per source.
type BatchCoordinator struct {
	gemini *Gemini
	window time.Duration
	queue  chan batchRequest
	seq    atomic.Uint64
}

func newBatchCoordinator(gemini *Gemini, window time.Duration) *BatchCoordinator {
	if gemini == nil {
		return nil
	}
	if window <= 0 {
		window = defaultAggregationWindow
	}
	return &BatchCoordinator{gemini: gemini, window: window, queue: make(chan batchRequest, 64)}
}

func NewBatchCoordinator(gemini *Gemini) *BatchCoordinator {
	b := newBatchCoordinator(gemini, defaultAggregationWindow)
	if b != nil {
		go b.loop()
	}
	return b
}

func newBatchCoordinatorForTest(gemini *Gemini, window time.Duration) *BatchCoordinator {
	b := newBatchCoordinator(gemini, window)
	if b != nil {
		go b.loop()
	}
	return b
}

// TranslateAggregatedBatchHTML reuses one coordinator for each Gemini client,
// so independently-started source jobs are eligible for the same 2-second
// aggregation window. A candidate coordinator is started only if it actually
// wins LoadOrStore, avoiding a leaked goroutine on every cache hit.
func TranslateAggregatedBatchHTML(ctx context.Context, gemini *Gemini, docs []BatchDocument, sourceLang, targetLang string) (map[string]string, error) {
	if gemini == nil {
		return nil, fmt.Errorf("Gemini API key is not configured")
	}
	if value, ok := coordinatorByGemini.Load(gemini); ok {
		return value.(*BatchCoordinator).TranslateBatchHTML(ctx, docs, sourceLang, targetLang)
	}
	candidate := newBatchCoordinator(gemini, defaultAggregationWindow)
	value, loaded := coordinatorByGemini.LoadOrStore(gemini, candidate)
	if !loaded {
		go candidate.loop()
	}
	return value.(*BatchCoordinator).TranslateBatchHTML(ctx, docs, sourceLang, targetLang)
}

func (b *BatchCoordinator) TranslateBatchHTML(ctx context.Context, docs []BatchDocument, sourceLang, targetLang string) (map[string]string, error) {
	if b == nil || b.gemini == nil {
		return nil, fmt.Errorf("Gemini batch coordinator is not configured")
	}
	if len(docs) == 0 {
		return map[string]string{}, nil
	}
	response := make(chan batchResponse, 1)
	req := batchRequest{ctx: ctx, docs: append([]BatchDocument(nil), docs...), sourceLang: sourceLang, targetLang: targetLang, response: response}
	select {
	case b.queue <- req:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case result := <-response:
		return result.translations, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *BatchCoordinator) loop() {
	for first := range b.queue {
		requests := []batchRequest{first}
		window := b.window
		if window <= 0 {
			window = defaultAggregationWindow
		}
		timer := time.NewTimer(window)
	collect:
		for {
			select {
			case req := <-b.queue:
				requests = append(requests, req)
			case <-timer.C:
				break collect
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		b.execute(requests)
	}
}

func (b *BatchCoordinator) execute(requests []batchRequest) {
	if len(requests) == 0 {
		return
	}
	// Translation direction is currently en -> zh-CN. Keep requests with a
	// different direction isolated rather than mixing semantics in one prompt.
	groups := map[string][]int{}
	for i, req := range requests {
		key := req.sourceLang + "\x00" + req.targetLang
		groups[key] = append(groups[key], i)
	}
	for _, indexes := range groups {
		b.executeGroup(requests, indexes)
	}
}

func (b *BatchCoordinator) executeGroup(requests []batchRequest, indexes []int) {
	if len(indexes) == 0 {
		return
	}
	type mapping struct {
		requestIndex int
		originalID   string
	}
	merged := make([]BatchDocument, 0)
	lookup := map[string]mapping{}
	for _, requestIndex := range indexes {
		req := requests[requestIndex]
		prefix := fmt.Sprintf("r%d-", b.seq.Add(1))
		for _, doc := range req.docs {
			id := prefix + doc.ID
			merged = append(merged, BatchDocument{ID: id, HTML: doc.HTML})
			lookup[id] = mapping{requestIndex: requestIndex, originalID: doc.ID}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	translated, err := b.translateMerged(ctx, merged, requests[indexes[0]].sourceLang, requests[indexes[0]].targetLang)
	cancel()

	perRequest := make(map[int]map[string]string, len(indexes))
	for _, requestIndex := range indexes {
		perRequest[requestIndex] = map[string]string{}
	}
	for mergedID, text := range translated {
		m, ok := lookup[mergedID]
		if !ok {
			continue
		}
		perRequest[m.requestIndex][m.originalID] = text
	}
	for _, requestIndex := range indexes {
		requests[requestIndex].response <- batchResponse{translations: perRequest[requestIndex], err: err}
	}
}

// translateMerged keeps small requests as one true Gemini batch. Once the
// merged text is larger than a normal Gemini pack, it fans individual
// documents out to a small worker pool. Each document still uses Gemini's
// chunk/pack logic, while long feeds no longer wait for every article serially.
func (b *BatchCoordinator) translateMerged(ctx context.Context, docs []BatchDocument, sourceLang, targetLang string) (map[string]string, error) {
	if len(docs) == 0 {
		return map[string]string{}, nil
	}
	totalRunes := 0
	for _, doc := range docs {
		totalRunes += len([]rune(htmlToPlainText(doc.HTML)))
	}
	if totalRunes <= geminiPackRunes {
		return b.gemini.TranslateBatchHTML(ctx, docs, sourceLang, targetLang)
	}

	type result struct {
		translations map[string]string
		err          error
	}
	jobs := make(chan BatchDocument)
	results := make(chan result, len(docs))
	workers := geminiDocumentWorkers
	if len(docs) < workers {
		workers = len(docs)
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for doc := range jobs {
				translated, err := b.gemini.TranslateBatchHTML(ctx, []BatchDocument{doc}, sourceLang, targetLang)
				results <- result{translations: translated, err: err}
			}
		}()
	}
	go func() {
		defer close(results)
		for _, doc := range docs {
			select {
			case jobs <- doc:
			case <-ctx.Done():
				close(jobs)
				wg.Wait()
				return
			}
		}
		close(jobs)
		wg.Wait()
	}()

	out := map[string]string{}
	var firstErr error
	for result := range results {
		for id, text := range result.translations {
			out[id] = text
		}
		if result.err != nil && firstErr == nil {
			firstErr = result.err
		}
	}
	if firstErr == nil && ctx.Err() != nil {
		firstErr = ctx.Err()
	}
	return out, firstErr
}

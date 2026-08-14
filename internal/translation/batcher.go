package translation

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const (
	defaultAggregationWindow = 2 * time.Second
	geminiSourceWorkers      = 2
	geminiDocumentWorkers    = 2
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

// BatchCoordinator collects source-level translation jobs for a short window
// and then schedules them through a bounded global worker pool. Each source
// completes independently: a slow long-form feed cannot keep a short feed in
// PROCESSING merely because both arrived in the same aggregation window.
type BatchCoordinator struct {
	gemini      *Gemini
	window      time.Duration
	queue       chan batchRequest
	sourceSlots chan struct{}
}

func newBatchCoordinator(gemini *Gemini, window time.Duration) *BatchCoordinator {
	if gemini == nil {
		return nil
	}
	if window <= 0 {
		window = defaultAggregationWindow
	}
	return &BatchCoordinator{
		gemini:      gemini,
		window:      window,
		queue:       make(chan batchRequest, 64),
		sourceSlots: make(chan struct{}, geminiSourceWorkers),
	}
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

// TranslateAggregatedBatchHTML reuses one coordinator for each Gemini client.
// The two-second window coalesces bursts before bounded scheduling, while each
// source remains a separate logical Gemini batch and has an independent result.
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
		// Scheduling is asynchronous so the coordinator can immediately collect
		// the next burst. sourceSlots is the global concurrency guard.
		for _, req := range requests {
			go b.executeRequest(req)
		}
	}
}

func (b *BatchCoordinator) executeRequest(req batchRequest) {
	select {
	case b.sourceSlots <- struct{}{}:
		defer func() { <-b.sourceSlots }()
	case <-req.ctx.Done():
		return
	}

	translated, err := b.translateSource(req.ctx, req.docs, req.sourceLang, req.targetLang)
	select {
	case req.response <- batchResponse{translations: translated, err: err}:
	case <-req.ctx.Done():
	}
}

// translateSource preserves a true multi-document Gemini request for small
// sources. Long sources fan their documents through a small worker pool; each
// document still uses Gemini's own chunk/pack logic.
func (b *BatchCoordinator) translateSource(ctx context.Context, docs []BatchDocument, sourceLang, targetLang string) (map[string]string, error) {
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

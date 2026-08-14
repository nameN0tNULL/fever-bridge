package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

func TestSourceJobsFirstRequestProcessesOnceThenReturnsReady(t *testing.T) {
	jobs := newSourceJobs()
	release := make(chan struct{})
	var calls atomic.Int32
	runner := func(context.Context) (feed.Parsed, error) {
		calls.Add(1)
		<-release
		return feed.Parsed{Title: "Ready", Items: []feed.Item{{Title: "Article", Content: "done"}}}, nil
	}

	first := jobs.getOrStart("source", runner)
	if first.Ready || first.State != jobProcessing {
		t.Fatalf("first=%#v", first)
	}
	second := jobs.getOrStart("source", runner)
	if second.Ready || second.State != jobProcessing {
		t.Fatalf("second=%#v", second)
	}
	if calls.Load() > 1 {
		t.Fatalf("duplicate background jobs: %d", calls.Load())
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		view := jobs.getOrStart("source", runner)
		if view.Ready {
			if view.Parsed.Title != "Ready" || len(view.Parsed.Items) != 1 {
				t.Fatalf("ready=%#v", view)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not become ready")
}

func TestSourceJobsServeStaleWhileRefreshing(t *testing.T) {
	jobs := newSourceJobs()
	jobs.mu.Lock()
	jobs.jobs["source"] = &sourceJob{
		state:      jobReady,
		parsed:     feed.Parsed{Title: "Old", Items: []feed.Item{{Title: "Old item"}}},
		hasReady:   true,
		readyUntil: time.Now().Add(-time.Second),
	}
	jobs.mu.Unlock()

	release := make(chan struct{})
	view := jobs.getOrStart("source", func(context.Context) (feed.Parsed, error) {
		<-release
		return feed.Parsed{Title: "New"}, nil
	})
	if !view.Ready || view.Parsed.Title != "Old" {
		t.Fatalf("expected stale ready result, got %#v", view)
	}
	close(release)
}

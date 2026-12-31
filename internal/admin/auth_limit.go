package admin

import (
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	maxAuthFailures = 8
	authWindow = 5 * time.Minute
	maxAuthPeers = 512
)

type authFailure struct {
	count int
	until time.Time
}

// This is a process-local, bounded guard. Never trust arbitrary forwarded
// client headers for a security decision. Behind a proxy, peers may share a
// bucket. Limit concurrent password verifications independently of peer.
type authLimiter struct {
	mu sync.Mutex
	failures map[string]authFailure
	slots chan struct{}
	now func() time.Time
}

func newAuthLimiter() *authLimiter {
	return &authLimiter{
		failures: make(map[string]authFailure),
		slots: make(chan struct{}, 4),
		now: time.Now,
	}
}

func authPeer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return "unknown"
}

// Call with mu held. A bounded shared overflow bucket prevents untrusted
// peer addresses from expanding memory indefinitely.
func (l *authLimiter) key(peer string, now time.Time) string {
	for k, f := range l.failures {
		if !now.Before(f.until) {
			delete(l.failures, k)
		}
	}
	if _, ok := l.failures[peer]; ok {
		return peer
	}
	if len(l.failures) >= maxAuthPeers-1 {
		return "overflow"
	}
	return peer
}

// retry returns the number of seconds until a peer may try again.
func (l *authLimiter) retry(peer string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	f := l.failures[l.key(peer, now)]
	if f.count < maxAuthFailures {
		return 0
	}
	return int(f.until.Sub(now)/time.Second) + 1
}

func (l *authLimiter) record(peer string, success bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	key := l.key(peer, now)
	if success {
		// Do not clear the shared overflow bucket on one peer's success.
		if key != "overflow" {
			delete(l.failures, key)
		}
		return
	}
	f := l.failures[key]
	if f.count == 0 {
		f.until = now.Add(authWindow)
	}
	f.count++
	l.failures[key] = f
}

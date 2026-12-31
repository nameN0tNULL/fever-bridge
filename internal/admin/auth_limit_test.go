package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAdminAuthenticationLimitsAndPrivateStatus(t *testing.T) {
	h := NewWithVerifier(http.NotFoundHandler(), nil, func(u, p string) bool {
		return u == "test-user" && p == "test-password"
	}).(*Handler)
	now := time.Unix(1234567890, 0)
	h.limit.now = func() time.Time { return now }
	call := func(pass, addr, spoof string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/admin/api/status", nil)
		r.RemoteAddr = addr
		r.Header.Set("X-Forwarded-For", spoof)
		if pass != "" { r.SetBasicAuth("test-user", pass) }
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "no-store" { t.Fatal("admin must not be cached") }
		return w
	}
	for i := 0; i < maxAuthFailures+1; i++ {
		if w := call("", "192.0.2.10:1234", ""); w.Code != 401 { t.Fatal("anonymous challenge counted as failure") }
	}
	for i := 0; i < maxAuthFailures; i++ {
		if w := call("wrong", "192.0.2.10:1234", "203.0.113.9"); w.Code != 401 { t.Fatalf("attempt %d: %d", i, w.Code) }
	}
	if w := call("wrong", "192.0.2.10:4321", "203.0.113.10"); w.Code != 429 || w.Header().Get("Retry-After") == "" { t.Fatal("spoofed header or changed port bypassed lockout") }
	if w := call("test-password", "192.0.2.11:1234", ""); w.Code != 200 { t.Fatal("unrelated peer blocked") }
	now = now.Add(authWindow + time.Second)
	w := call("test-password", "192.0.2.10:1234", "")
	var data map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data["status"] != "ok" { t.Fatalf("authenticated status unavailable: %d", w.Code) }
}

func TestAuthLimiterBounded(t *testing.T) {
	l := newAuthLimiter()
	for i := 0; i < maxAuthPeers*2; i++ { l.record(time.Unix(int64(i), 0).String(), false) }
	if len(l.failures) > maxAuthPeers { t.Fatal("auth failure map grew unbounded") }
}

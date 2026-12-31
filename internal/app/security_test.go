package app

import (
	"strings"
	"testing"
)

func TestSafeJobErrorRedactsCredentials(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "fake-test-key-not-real")
	raw := "HTTP status 429 at https://example.com/rss/private-path?token=private-query\nAuthorization: Bearer test-bearer-123, key=fake-test-key-not-real"
	got := safeJobError(raw)
	for _, secret := range []string{"private-path", "private-query", "test-bearer-123", "fake-test-key-not-real", "\n"} {
		if strings.Contains(got, secret) { t.Fatalf("job error exposed %q", secret) }
	}
	if !strings.Contains(got, "429") { t.Fatal("diagnostic status was removed") }
}

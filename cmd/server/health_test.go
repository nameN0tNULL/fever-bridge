package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestPublicHealthMinimal(t *testing.T) {
	for _, status := range []string{"ok", "degraded", "setup_required"} {
		w := httptest.NewRecorder()
		writePublicHealth(w, status)
		var data map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || len(data) != 1 || data["status"] != status {
			t.Fatalf("unexpected public health payload: %s", w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Code != 200 {
			t.Fatal("public health response is not compatible with existing probes")
		}
	}
}

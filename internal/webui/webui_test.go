package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebUI_ServesEmbeddedConsoleAndAssets(t *testing.T) {
	h := Handler()
	for _, path := range []string{"/", "/styles.css", "/app.js"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d", path, rec.Code)
		}
		if rec.Body.Len() < 200 {
			t.Fatalf("GET %s body unexpectedly small (%d bytes)", path, rec.Body.Len())
		}
		if path == "/" {
			body := rec.Body.String()
			for _, token := range []string{"QHY Q-Focuser", "Hold", "Sync", "MaxStep"} {
				if !strings.Contains(body, token) {
					t.Fatalf("index.html missing expected UI token %q", token)
				}
			}
			if strings.Contains(body, "fonts.googleapis.com") || strings.Contains(body, "cdn.") {
				t.Fatalf("index.html must be 100%% offline self-contained without external CDNs")
			}
		}
	}
}

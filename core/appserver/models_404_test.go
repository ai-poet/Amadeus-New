package appserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestMissingHandModelReturns404InsteadOfIndexHTML(t *testing.T) {
	webFS := fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><html><body>app</body></html>")},
	}
	h, err := NewHandler(Options{
		WebFS:       webFS,
		BackendMode: BackendModeCloud,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	for _, p := range []string{
		"/models/hand/hand_landmarker.task",
		"/models/hand/vision_wasm_internal.wasm",
		"/models/hand/vision_wasm_internal.js",
		"/sprites-hd/variants.v1.json",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s returned %d, want 404 (must not fall back to index.html)", p, rec.Code)
		}
	}
}

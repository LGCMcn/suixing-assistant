package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedMobileAssets(t *testing.T) {
	a := &app{origin: "https://example.invalid"}
	handler := a.handler()
	get := func(path, mime string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", a.origin+path, nil))
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), mime) {
			t.Fatalf("%s returned %d (%s)", path, w.Code, w.Header().Get("Content-Type"))
		}
		return w
	}
	manifest := get("/manifest.webmanifest", "application/manifest+json")
	var doc struct{ Icons []struct{ Src string } }
	if err := json.Unmarshal(manifest.Body.Bytes(), &doc); err != nil || len(doc.Icons) < 2 {
		t.Fatal("missing mobile icons")
	}
	for _, icon := range doc.Icons {
		if !strings.HasPrefix(icon.Src, "/icons/") {
			t.Fatal("manifest icon must be local")
		}
		get(icon.Src, "image/png")
	}
}

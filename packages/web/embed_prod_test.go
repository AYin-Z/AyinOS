//go:build cockpit_embed

package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestEmbeddedCockpitServesProductionAssets(t *testing.T) {
	t.Parallel()
	handler := NewCockpit(CockpitConfig{})
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response
	}

	index := get("/")
	if index.Code != http.StatusOK || !strings.Contains(index.Body.String(), `id="root"`) {
		t.Fatalf("embedded SPA index missing: status %d", index.Code)
	}
	if contentType := index.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "text/html") {
		t.Fatalf("index Content-Type = %q", contentType)
	}

	pattern := regexp.MustCompile(`(?:src|href)="\./(assets/[^"]+\.(?:js|css))"`)
	found := make(map[string]bool)
	for _, match := range pattern.FindAllStringSubmatch(index.Body.String(), -1) {
		path := match[1]
		asset := get("/" + path)
		contentType := asset.Header().Get("Content-Type")
		if asset.Code != http.StatusOK || asset.Body.Len() == 0 || strings.HasPrefix(contentType, "text/html") {
			t.Fatalf("asset %s: status %d, %d bytes, type %q", path, asset.Code, asset.Body.Len(), contentType)
		}
		found["js"] = found["js"] || strings.HasSuffix(path, ".js")
		found["css"] = found["css"] || strings.HasSuffix(path, ".css")
	}
	if !found["js"] || !found["css"] {
		t.Fatal("index must reference relative JS and CSS assets")
	}

	if err := fs.WalkDir(cockpitDist, "webdist", func(path string, _ fs.DirEntry, err error) error {
		if strings.HasSuffix(path, ".map") {
			t.Errorf("unexpected embedded source map %s", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/assets/unknown.js", "/api/v1/not-registered"} {
		if response := get(path); response.Code != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404", path, response.Code)
		}
	}
}

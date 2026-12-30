package frontend

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// fork alexdev: a copy of these files kept by the browser or by a CDN would
// leave people on the previous version.
func TestCacheHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	Routes(router, &Handler{ServeFrontend: true})

	for _, tc := range []struct {
		path, cache string
		status      int
	}{
		{"/", "no-cache, no-store, must-revalidate", http.StatusOK},
		{"/home", "no-cache, no-store, must-revalidate", http.StatusOK},
		{"/api/update-app", "no-cache, no-store, must-revalidate", http.StatusOK},
		{"/assets/of-another-version.js", "no-cache, no-store, must-revalidate", http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || w.Header().Get("Cache-Control") != tc.cache {
			t.Errorf("%s: %d %q", tc.path, w.Code, w.Header().Get("Cache-Control"))
		}
		if w.Header().Get("Cloudflare-CDN-Cache-Control") != "no-store" {
			t.Errorf("%s may be kept by the CDN", tc.path)
		}
	}

	for _, path := range []string{"/", "/index.html", "/sw.js", "/registerSW.js", "/manifest.webmanifest"} {
		if !decidesVersion(path) {
			t.Errorf("%s decides the version", path)
		}
	}
	if decidesVersion("/assets/index-abc.js") || decidesVersion("/favicon.ico") {
		t.Error("files with their own name can be kept")
	}
}

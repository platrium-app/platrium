package ui

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestServeStatic(t *testing.T) {
	script := strings.Repeat("console.log('platrium');", 200)
	handler := serveStatic(fstest.MapFS{
		"index.html":          {Data: []byte("<!doctype html><title>Platrium</title>")},
		"index.js":            {Data: []byte("// service worker")},
		"assets/app-abc.js":   {Data: []byte(script)},
		"assets/sdk-abc.wasm": {Data: []byte("\x00asm" + script)},
		"assets/font.woff2":   {Data: []byte(script)},
	})

	const forever, check = "public, max-age=31536000, immutable", "no-cache"
	for _, tc := range []struct {
		path     string
		status   int
		cache    string
		gzipped  bool
		contains string
	}{
		{"/", 200, check, true, "<!doctype html>"},
		{"/folder/some-id", 200, check, true, "<!doctype html>"},
		{"/assets", 200, check, true, "<!doctype html>"},
		{"/index.js", 200, check, true, "service worker"},
		{"/assets/app-abc.js", 200, forever, true, "platrium"},
		{"/assets/sdk-abc.wasm", 200, forever, true, "platrium"},
		{"/assets/font.woff2", 200, forever, false, "platrium"},
		{"/assets/app-old.js", 404, "no-store", false, "not found"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest("GET", tc.path, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			req.Header.Set("Range", "bytes=0-3")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.cache {
				t.Errorf("Cache-Control = %q, want %q", got, tc.cache)
			}
			if got := rec.Header().Get("Content-Encoding") == "gzip"; got != tc.gzipped {
				t.Errorf("gzipped = %v, want %v", got, tc.gzipped)
			}
			var body io.Reader = rec.Body
			if tc.gzipped {
				var err error
				if body, err = gzip.NewReader(rec.Body); err != nil {
					t.Fatal(err)
				}
			}
			data, err := io.ReadAll(body)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), tc.contains) {
				t.Errorf("body = %.60q, want it to contain %q", data, tc.contains)
			}
		})
	}
}

func TestServeStaticWithoutCompression(t *testing.T) {
	handler := serveStatic(fstest.MapFS{"index.html": {Data: []byte("page")}})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Body.String() != "page" || rec.Header().Get("Content-Encoding") != "" {
		t.Errorf("got %q encoded as %q", rec.Body, rec.Header().Get("Content-Encoding"))
	}
}

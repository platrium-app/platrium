//go:build !embed_ui

package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDevProxySendsViteItsOwnHost(t *testing.T) {
	var host, forwarded string
	vite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, forwarded = r.Host, r.Header.Get("X-Forwarded-Host")
	}))
	defer vite.Close()
	t.Setenv("DEV_UI_PROXY", vite.URL)

	req := httptest.NewRequest("GET", "/folder/1", nil)
	req.Host = "example.trycloudflare.com"
	Handler().ServeHTTP(httptest.NewRecorder(), req)

	if want := strings.TrimPrefix(vite.URL, "http://"); host != want {
		t.Errorf("Vite saw host %q, want %q", host, want)
	}
	if forwarded != "example.trycloudflare.com" {
		t.Errorf("X-Forwarded-Host = %q", forwarded)
	}
}

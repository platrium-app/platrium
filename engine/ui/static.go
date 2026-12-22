package ui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/go-chi/chi/v5/middleware"
)

// compressible lists the types worth compressing. Fonts and images already are.
var compressible = []string{
	"text/html",
	"text/css",
	"text/javascript",
	"application/json",
	"application/manifest+json",
	"application/wasm",
	"image/svg+xml",
}

// serveStatic serves the built web app from files. Paths that aren't a file get
// index.html, since the app does its own routing.
func serveStatic(files fs.FS) http.Handler {
	server := http.FileServerFS(files)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		// Vite puts a hash of the content in the names under assets/, so what a
		// name stands for never changes.
		isAsset := strings.HasPrefix(name, "assets/")

		info, err := fs.Stat(files, name)
		found := err == nil && !info.IsDir()
		switch {
		case found && isAsset:
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		case isAsset:
			// An old page asking for a file from before an update. The app
			// reloads on this; index.html would only look like broken code.
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		default:
			// These keep their names across updates, so they are always checked.
			w.Header().Set("Cache-Control", "no-cache")
			if !found {
				r.URL.Path = "/"
			}
		}

		// A range counts bytes of the file, which compression would change.
		r.Header.Del("Range")
		server.ServeHTTP(w, r)
	})

	return middleware.Compress(5, compressible...)(handler)
}

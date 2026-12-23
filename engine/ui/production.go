//go:build embed_ui

package ui

import (
	"embed"
	"io/fs"
	"log"
	"net/http"
)

//go:embed dist/*
var distFS embed.FS

// Handler serves the embedded statically compiled React SPA.
// This file is only compiled when the 'embed_ui' build tag IS provided.
func Handler(string) http.Handler {
	log.Println("UI: Running in PROD mode, serving embedded static files")

	subFS, err := fs.Sub(distFS, "dist")
	if err != nil {
		log.Fatalf("failed to create sub filesystem for UI: %v", err)
	}
	return serveStatic(subFS)
}

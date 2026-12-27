//go:build !ee

package main

import "platrium/internal/app"

// extend returns what the edition adds to every process.
func extend(*app.App) app.Extension { return app.Extension{} }

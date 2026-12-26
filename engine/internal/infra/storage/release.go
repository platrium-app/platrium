//go:build embed_ui

package storage

// DevelopmentTypes returns nothing in a release.
func DevelopmentTypes(Queues) []Type { return nil }

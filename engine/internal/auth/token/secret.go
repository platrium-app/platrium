// Package token issues and validates the bearer credentials held by native
// clients (registered devices) and apps (CLI, FUSE, scripts).
//
// A token is a high-entropy opaque secret. Only its SHA-256 is stored, and
// revoking a token deletes its row. Tokens that belong to a device carry the
// device with them: deleting either deletes both.
package token

import (
	"strings"

	"platrium/internal/secrets"
)

// Prefix marks platrium bearer tokens so they are recognisable in logs and by
// secret scanners.
const Prefix = "plt_"

const prefixDisplayLen = len(Prefix) + 4

// Generate returns a new random secret and the values to persist for it.
func Generate() (secret, hash, display string) {
	secret = secrets.NewToken(Prefix)
	return secret, secrets.HashToken(secret), secret[:prefixDisplayLen]
}

// LooksLikeToken reports whether a bearer value has the platrium token shape.
func LooksLikeToken(v string) bool { return strings.HasPrefix(v, Prefix) }

package licensing

import (
	"crypto/ed25519"
	"encoding/base64"

	"platrium/internal/ee/licensing/licensekey"
)

// Roots are the public keys that every license leads back to. Their private halves are never
// on a server. "platrium-license root" makes one and prints its line.
//
// This isn't a setting, or anybody could trust a key of their own.
var Roots = licensekey.Roots{}

// publicKey reads a key of the list. A wrong one stops the program right away.
func publicKey(text string) ed25519.PublicKey {
	key, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(key) != ed25519.PublicKeySize {
		panic("licensing: a root key is malformed")
	}
	return key
}

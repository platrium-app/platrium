// Package secrets is the engine's one source of key material. A single
// operator-supplied PLATRIUM_SECRET_KEY, identical on every replica, is
// expanded into independent per-purpose keys, so HTTP signing and at-rest
// encryption never share raw key bytes.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Config is the operator-facing configuration. There is deliberately no default:
// a built-in key would make everything sealed under it effectively plaintext.
type Config struct {
	Key string `env:"PLATRIUM_SECRET_KEY,required,notEmpty" help:"One random secret for the whole installation. Keep it: what is encrypted with it can't be read with another."`
}

// Purpose names what a derived key is for. Each purpose gets an unrelated key.
type Purpose string

const (
	// PurposeHTTPSigning keys upload/download passports and chunk receipts.
	PurposeHTTPSigning Purpose = "http-signing"
	// PurposeAtRest keys the encryption of secrets stored in the database.
	PurposeAtRest Purpose = "at-rest"
	// PurposeAuthFlow keys the sealed cookies that carry a sign-in in progress.
	PurposeAuthFlow Purpose = "auth-flow"
	// PurposeFingerprint makes the value that shows whether two keys are the same.
	PurposeFingerprint Purpose = "fingerprint"
	// PurposeDigest keys what shows whether a secret is still the same.
	PurposeDigest Purpose = "digest"
)

// NewToken returns 256 random bits behind a prefix, which says what the token is for.
func NewToken(prefix string) string {
	b := make([]byte, 32)
	rand.Read(b) // it never fails
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// HashToken returns the hex SHA-256 of a token, which is all that is stored. Tokens are
// random enough that a fast hash without a salt will do.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// sealPrefix marks a sealed value and its format version, so the format (or
// the key) can change later while old values stay readable.
const sealPrefix = "enc:v1:"

// ErrNotSealed means a value does not carry the sealed-value prefix.
var ErrNotSealed = errors.New("secrets: value is not sealed")

// Keyring derives purpose keys from the master key.
type Keyring struct {
	master []byte
}

// New builds a keyring from a master key.
func New(master string) *Keyring { return &Keyring{master: []byte(master)} }

// Fingerprint tells two master keys apart without giving away either. It is
// saved in the database, to notice an engine that was started with another key.
func (k *Keyring) Fingerprint() string {
	return hex.EncodeToString(k.derive(PurposeFingerprint)[:16])
}

func (k *Keyring) derive(p Purpose) []byte {
	key, err := hkdf.Key(sha256.New, k.master, nil, "platrium/"+string(p), 32)
	if err != nil { // only possible for an absurd output length
		panic(fmt.Sprintf("secrets: derive %s: %v", p, err))
	}
	return key
}

// SigningSecret is the key for HMAC signing, hex encoded.
func (k *Keyring) SigningSecret() string {
	return hex.EncodeToString(k.derive(PurposeHTTPSigning))
}

// Digest shows whether a text is the same as another, without giving away either.
func (k *Keyring) Digest(text string) string {
	mac := hmac.New(sha256.New, k.derive(PurposeDigest))
	mac.Write([]byte(text))
	return hex.EncodeToString(mac.Sum(nil))
}

// Sealer encrypts and authenticates values under the key of one purpose, so a
// value sealed for one purpose never opens for another.
type Sealer struct {
	gcm cipher.AEAD
}

// Sealer returns the sealer for a purpose.
func (k *Keyring) Sealer(p Purpose) *Sealer {
	block, err := aes.NewCipher(k.derive(p))
	if err != nil {
		panic(fmt.Sprintf("secrets: cipher: %v", err))
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(fmt.Sprintf("secrets: gcm: %v", err))
	}
	return &Sealer{gcm: gcm}
}

// Seal encrypts plaintext for storage in the database. context is authenticated
// but not stored (use the owning row's ID): a sealed value copied onto another
// row will not open there.
func (k *Keyring) Seal(plaintext, context string) (string, error) {
	return k.Sealer(PurposeAtRest).Seal(plaintext, context)
}

// Open decrypts a value produced by Seal with the same context.
func (k *Keyring) Open(sealed, context string) (string, error) {
	return k.Sealer(PurposeAtRest).Open(sealed, context)
}

// SealValues is Seal for several named values together. No values give an empty string.
func (k *Keyring) SealValues(values map[string]string, context string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return k.Seal(string(raw), context)
}

// OpenValues is the reverse of SealValues.
func (k *Keyring) OpenValues(sealed, context string) (map[string]string, error) {
	values := map[string]string{}
	if sealed == "" {
		return values, nil
	}
	plain, err := k.Open(sealed, context)
	if err == nil {
		err = json.Unmarshal([]byte(plain), &values)
	}
	return values, err
}

// Seal encrypts plaintext. context is authenticated but not stored.
func (s *Sealer) Seal(plaintext, context string) (string, error) {
	gcm := s.gcm
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("secrets: nonce: %w", err)
	}
	out := gcm.Seal(nonce, nonce, []byte(plaintext), []byte(context))
	return sealPrefix + base64.RawURLEncoding.EncodeToString(out), nil
}

// Open decrypts a value produced by Seal with the same context.
func (s *Sealer) Open(sealed, context string) (string, error) {
	body, ok := strings.CutPrefix(sealed, sealPrefix)
	if !ok {
		return "", ErrNotSealed
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	gcm := s.gcm
	if err != nil || len(raw) < gcm.NonceSize() {
		return "", errors.New("secrets: malformed sealed value")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(context))
	if err != nil {
		return "", errors.New("secrets: cannot open sealed value (wrong key or context)")
	}
	return string(plain), nil
}

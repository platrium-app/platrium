// Package ticket signs the stateless grants Platrium hands to clients.
//
// A ticket is a small signed token that says "the server authorized this, for
// this long". The server keeps no record of it: it only has to check the
// signature to trust it later, so transfers work across replicas and survive
// restarts. Upload tickets carry the plan for one file; download tickets carry
// the right to read one version of one file.
//
// A token looks like `v1.<payload>.<mac>`. The payload is JSON holding the
// ticket's kind, its expiry and the caller's claims. The MAC is an
// HMAC-SHA256 under a key derived for that kind alone, so a ticket of one kind
// can never be accepted as another, and a receipt can never pass as a ticket.
package ticket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Kind says what a ticket is for. It is covered by the signature.
type Kind string

const (
	// KindUpload is the server's plan for one file being uploaded.
	KindUpload Kind = "upl"
	// KindDownload is the right to read one version of one file.
	KindDownload Kind = "dl"
)

var (
	// ErrInvalid means the token is malformed, signed with another key, or of
	// another kind.
	ErrInvalid = errors.New("ticket: invalid")
	// ErrExpired means the token is genuine but past its expiry.
	ErrExpired = errors.New("ticket: expired")
)

const version = "v1"

// Signer issues and checks tickets and chunk receipts.
type Signer struct {
	root []byte
}

// NewSigner returns a Signer for the cluster's shared signing secret.
func NewSigner(secret string) *Signer {
	return &Signer{root: []byte(secret)}
}

// subkey derives the key for one purpose, so no signature made for one
// purpose is valid for another.
func (s *Signer) subkey(purpose string) []byte {
	h := hmac.New(sha256.New, s.root)
	h.Write([]byte("platrium/ticket/" + version + "/" + purpose))
	return h.Sum(nil)
}

func (s *Signer) mac(purpose, data string) []byte {
	h := hmac.New(sha256.New, s.subkey(purpose))
	h.Write([]byte(data))
	return h.Sum(nil)
}

type envelope struct {
	Kind    Kind            `json:"k"`
	Expires int64           `json:"x"`
	Claims  json.RawMessage `json:"c"`
}

var b64 = base64.RawURLEncoding

// Seal signs claims into a token of the given kind that expires after ttl.
func (s *Signer) Seal(kind Kind, ttl time.Duration, claims any) (string, error) {
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(envelope{Kind: kind, Expires: time.Now().Add(ttl).Unix(), Claims: raw})
	if err != nil {
		return "", err
	}
	body := version + "." + b64.EncodeToString(payload)
	return body + "." + b64.EncodeToString(s.mac(string(kind), body)), nil
}

// Open verifies a token of the given kind and decodes its claims into dst.
// It returns ErrExpired for a genuine token past its expiry.
func (s *Signer) Open(kind Kind, token string, dst any) error {
	return s.open(kind, token, dst, 0)
}

// OpenExpired is Open that also accepts a genuine token that expired no more
// than grace ago. It exists for refreshing a ticket: the refresh re-checks the
// caller's access from scratch, so an old signature proves only what was
// planned, never what is allowed now.
func (s *Signer) OpenExpired(kind Kind, token string, dst any, grace time.Duration) error {
	return s.open(kind, token, dst, grace)
}

func (s *Signer) open(kind Kind, token string, dst any, grace time.Duration) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != version {
		return ErrInvalid
	}
	body := parts[0] + "." + parts[1]
	got, err := b64.DecodeString(parts[2])
	if err != nil || !hmac.Equal(got, s.mac(string(kind), body)) {
		return ErrInvalid
	}
	payload, err := b64.DecodeString(parts[1])
	if err != nil {
		return ErrInvalid
	}
	var env envelope
	if err := json.Unmarshal(payload, &env); err != nil || env.Kind != kind {
		return ErrInvalid
	}
	if time.Now().After(time.Unix(env.Expires, 0).Add(grace)) {
		return ErrExpired
	}
	if err := json.Unmarshal(env.Claims, dst); err != nil {
		return ErrInvalid
	}
	return nil
}

// Receipt proves the server authorized a chunk hash for one planned upload.
//
// bindID names that upload (an upload ticket's version ID), so a receipt for
// one file cannot be spent on another. When eof is set the receipt is the
// final-chunk flavor: the commit demands it on the last chunk of a file and on
// no other, which keeps a list cut short from being saved as a whole file.
func (s *Signer) Receipt(bindID, hash string, eof bool) string {
	payload := bindID + ":" + hash
	if eof {
		payload += ":EOF_CHUNK"
	}
	return hex.EncodeToString(s.mac("receipt", payload))
}

// ReceiptValid reports whether receipt is the one Receipt would issue.
func (s *Signer) ReceiptValid(bindID, hash string, eof bool, receipt string) bool {
	return hmac.Equal([]byte(receipt), []byte(s.Receipt(bindID, hash, eof)))
}

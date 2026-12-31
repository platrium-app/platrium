// Package licensekey is the text of a license: what is in it, how it is signed, and how that
// is checked. Checking takes no connection, only the public root keys.
//
// A root key, which is never on a server, signs an Issuer. The key of the issuer signs
// licenses, and each license brings its issuer along.
package licensekey

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Billing is how a subscription follows the number of users.
type Billing string

const (
	Fixed     Billing = "fixed"     // up to License.Users
	Growing   Billing = "growing"   // any number, and it is billed
	Unlimited Billing = "unlimited" // any number, and nobody counts
)

// License is what one installation may use. A field can be added at any time: a server that
// doesn't know it ignores it, unless it is in Critical. A field never changes its meaning.
type License struct {
	ID string `json:"id"`
	// Installation and InstallationKey are the only installation it is for.
	Installation    string            `json:"installation"`
	InstallationKey ed25519.PublicKey `json:"installation_key"`
	Customer        string            `json:"customer"`
	Plan            string            `json:"plan"`
	// Trial says that nobody paid for it.
	Trial   bool    `json:"trial,omitempty"`
	Billing Billing `json:"billing"`
	// Users is how many there may be. Nil means any number.
	Users    *int      `json:"users,omitempty"`
	IssuedAt time.Time `json:"issued_at"`
	// PaidUntil is when the next payment is due. EndsAt is some days later, and is what counts.
	PaidUntil time.Time `json:"paid_until"`
	EndsAt    time.Time `json:"ends_at"`
	// Critical names the fields that a server has to know to use this license.
	Critical []string `json:"critical,omitempty"`
}

// known are the fields that may be in License.Critical.
var known = []string{
	"id", "installation", "installation_key", "customer", "plan", "trial", "billing", "users", "issued_at", "paid_until", "ends_at",
}

// Issuer is who may sign licenses. None of them may end after the issuer does.
type Issuer struct {
	Key ed25519.PublicKey `json:"key"`
	// Root is the name of the root key that signed this.
	Root   string    `json:"root"`
	EndsAt time.Time `json:"ends_at"`
}

// Request is what an installation gives to whoever issues its license.
type Request struct {
	Installation    string            `json:"installation"`
	InstallationKey ed25519.PublicKey `json:"installation_key"`
}

// Roots are the public root keys by name.
type Roots map[string]ed25519.PublicKey

// What a text starts with is signed too, so none can pass as one of another kind.
const (
	licensePrefix = "platrium_license_v1."
	issuerPrefix  = "platrium_issuer_v1."
	requestPrefix = "platrium_request_v1."
)

var (
	ErrMalformed = errors.New("this isn't a whole license")
	ErrUntrusted = errors.New("this license wasn't issued by Platrium")
	ErrTooNew    = errors.New("update Platrium to use this license")
)

var encoding = base64.RawURLEncoding.Strict()

// sign returns "<prefix><content>.<signature>".
func sign(prefix string, content any, key ed25519.PrivateKey) (string, error) {
	raw, err := json.Marshal(content)
	if err != nil {
		return "", err
	}
	text := prefix + encoding.EncodeToString(raw)
	return text + "." + encoding.EncodeToString(ed25519.Sign(key, []byte(text))), nil
}

// open reads the content of a signed text. It is only to be trusted once verify says so.
func open(prefix, text string, content any) (verify func(ed25519.PublicKey) bool, err error) {
	signed, signature, ok := cutLast(text)
	body, ours := strings.CutPrefix(signed, prefix)
	if !ok || !ours {
		return nil, ErrMalformed
	}
	raw, err := encoding.DecodeString(body)
	if err != nil {
		return nil, ErrMalformed
	}
	sig, err := encoding.DecodeString(signature)
	if err != nil || json.Unmarshal(raw, content) != nil {
		return nil, ErrMalformed
	}
	return func(key ed25519.PublicKey) bool {
		return len(key) == ed25519.PublicKeySize && ed25519.Verify(key, []byte(signed), sig)
	}, nil
}

func cutLast(text string) (before, after string, ok bool) {
	i := strings.LastIndexByte(text, '.')
	if i < 0 {
		return "", "", false
	}
	return text[:i], text[i+1:], true
}

// Certify returns the text of an issuer, signed by a root key.
func Certify(i Issuer, root ed25519.PrivateKey) (string, error) { return sign(issuerPrefix, i, root) }

// Issue returns the text of a license. The issuer is what Certify returned for the key.
func Issue(l License, issuer string, key ed25519.PrivateKey) (string, error) {
	var by Issuer
	if _, err := open(issuerPrefix, issuer, &by); err != nil {
		return "", errors.New("this isn't an issuer")
	}
	switch {
	case !by.Key.Equal(key.Public()):
		return "", errors.New("the issuer has another key")
	case l.EndsAt.After(by.EndsAt):
		return "", fmt.Errorf("the license would end after its issuer, on %s", by.EndsAt.Format(time.DateOnly))
	case (l.Billing == Fixed) != (l.Users != nil):
		return "", errors.New("a fixed license has a number of users, and no other has one")
	}
	text, err := sign(licensePrefix, l, key)
	return text + "." + strings.TrimPrefix(issuer, issuerPrefix), err
}

// Read returns what is in the text of a license if a root key vouches for it. It says nothing
// about which installation it is for and whether it has ended.
func Read(text string, roots Roots) (*License, error) {
	// Licenses are copied from emails, which may break lines.
	parts := strings.Split(strings.Join(strings.Fields(text), ""), ".")
	if len(parts) != 5 {
		return nil, ErrMalformed
	}
	var by Issuer
	vouched, err := open(issuerPrefix, issuerPrefix+parts[3]+"."+parts[4], &by)
	if err != nil {
		return nil, err
	}
	var l License
	signed, err := open(licensePrefix, strings.Join(parts[:3], "."), &l)
	if err != nil {
		return nil, err
	}
	if !vouched(roots[by.Root]) || !signed(by.Key) || l.EndsAt.After(by.EndsAt) {
		return nil, ErrUntrusted
	}
	for _, field := range l.Critical {
		if !slices.Contains(known, field) {
			return nil, ErrTooNew
		}
	}
	return &l, nil
}

// NewRequest returns the text of a request, signed by the installation itself.
func NewRequest(installation string, key ed25519.PrivateKey) (string, error) {
	return sign(requestPrefix, Request{installation, key.Public().(ed25519.PublicKey)}, key)
}

// ReadRequest returns what is in the text of a request, if all of it is there.
func ReadRequest(text string) (*Request, error) {
	var r Request
	signed, err := open(requestPrefix, strings.Join(strings.Fields(text), ""), &r)
	if err != nil || !signed(r.InstallationKey) {
		return nil, errors.New("this isn't a whole request")
	}
	return &r, nil
}

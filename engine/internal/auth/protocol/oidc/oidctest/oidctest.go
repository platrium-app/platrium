// Package oidctest is a small OpenID provider for tests.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// Provider is a minimal but real OpenID provider: discovery, signing keys, and a
// token endpoint that enforces the client secret and PKCE, issuing RSA-signed
// ID tokens. It lets the flow run end to end without a network.
type Provider struct {
	t   testing.TB
	srv *httptest.Server
	key *rsa.PrivateKey

	ClientID, ClientSecret string

	mu    sync.Mutex
	codes map[string]issuedCode

	// idClaims builds the ID token claims for an issued code. Tests override
	// individual fields through Tweak.
	Tweak func(claims map[string]any)
	// Userinfo, when set, is served at /userinfo.
	Userinfo map[string]any
	// ReportedSuffix is appended to the issuer the provider reports about
	// itself ("/" mimics Auth0) while it is still reached without it.
	ReportedSuffix string
}

type issuedCode struct {
	challenge, nonce, redirectURI string
}

// New returns a provider that works until the test ends.
func New(t testing.TB) *Provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &Provider{t: t, key: key, ClientID: "platrium-client", ClientSecret: "client-secret", codes: map[string]issuedCode{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", f.discovery)
	mux.HandleFunc("/jwks", f.jwks)
	mux.HandleFunc("/token", f.token)
	mux.HandleFunc("/userinfo", f.userinfoHandler)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// Issuer is where it is.
func (f *Provider) Issuer() string { return f.srv.URL }

// reportedIssuer is how the provider names itself in discovery and in tokens.
func (f *Provider) reportedIssuer() string { return f.srv.URL + f.ReportedSuffix }

func (f *Provider) discovery(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                f.reportedIssuer(),
		"authorization_endpoint":                f.Issuer() + "/authorize",
		"token_endpoint":                        f.Issuer() + "/token",
		"jwks_uri":                              f.Issuer() + "/jwks",
		"userinfo_endpoint":                     f.Issuer() + "/userinfo",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (f *Provider) jwks(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &f.key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
}

func (f *Provider) userinfoHandler(w http.ResponseWriter, r *http.Request) {
	if f.Userinfo == nil {
		http.NotFound(w, r)
		return
	}
	json.NewEncoder(w).Encode(f.Userinfo)
}

// Authorize plays the part of the user approving the request: it takes the
// URL Platrium sent the browser to and returns the code and state the provider
// would redirect back with.
func (f *Provider) Authorize(authURL string) (code, state string) {
	f.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		f.t.Fatal(err)
	}
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("client_id") != f.ClientID || q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" {
		f.t.Fatalf("bad authorization request: %s", authURL)
	}
	code = "code-" + q.Get("state")[:8]
	f.mu.Lock()
	f.codes[code] = issuedCode{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirectURI: q.Get("redirect_uri")}
	f.mu.Unlock()
	return code, q.Get("state")
}

func (f *Provider) token(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(msg string) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": msg})
	}
	r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	} else if u, err := url.QueryUnescape(id); err == nil {
		id = u
	}
	if id != f.ClientID || secret != f.ClientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
		return
	}
	f.mu.Lock()
	c, ok := f.codes[r.PostForm.Get("code")]
	f.mu.Unlock()
	if !ok {
		fail("unknown code")
		return
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
		fail("PKCE verification failed")
		return
	}
	if r.PostForm.Get("redirect_uri") != c.redirectURI {
		fail("redirect_uri mismatch")
		return
	}

	f.mu.Lock()
	delete(f.codes, r.PostForm.Get("code")) // single use, once the request is valid
	f.mu.Unlock()

	claims := map[string]any{
		"iss": f.reportedIssuer(), "sub": "user-1", "aud": f.ClientID, "nonce": c.nonce,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		"email": "alice@acme.com", "email_verified": true, "name": "Alice",
		"picture": "https://img.example/alice.png",
	}
	if f.Tweak != nil {
		f.Tweak(claims)
	}
	json.NewEncoder(w).Encode(map[string]any{
		"access_token": "at", "token_type": "Bearer", "expires_in": 3600,
		"id_token": f.sign(claims),
	})
}

func (f *Provider) sign(claims map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: f.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	if err != nil {
		f.t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		f.t.Fatal(err)
	}
	return raw
}

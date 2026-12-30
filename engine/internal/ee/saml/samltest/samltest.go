//go:build ee

// Package samltest is an identity provider for tests that speaks SAML.
package samltest

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/x/samlidp"
)

// Provider signs in one person, whoever asks.
type Provider struct {
	t   testing.TB
	url string
	key *rsa.PrivateKey
	// certificate is of the key.
	certificate *x509.Certificate

	// Person is who signs in.
	Person samlidp.Subject
	// Refuses says that nobody can sign in.
	Refuses bool
	// WantsSigned says that requests have to be signed.
	WantsSigned bool
	// Platrium is its metadata, if the administrator entered that and not only the addresses.
	Platrium []byte
	// Change changes what it says about the person before it is signed.
	Change func(*saml.Assertion) error
}

func New(t testing.TB) *Provider {
	p := &Provider{t: t}
	p.NewKey()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(p.Metadata()) }))
	t.Cleanup(server.Close)
	p.url = server.URL
	p.Person = samlidp.Subject{NameID: "ada", NameIDFormat: saml.PersistentNameIDFormat, Attributes: Attributes("email", "ada@acme.com", "displayName", "Ada")}
	return p
}

// Attributes are pairs of a name and its value.
func Attributes(pairs ...string) []samlidp.Attribute {
	var out []samlidp.Attribute
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, samlidp.Attribute{Name: pairs[i], Values: []string{pairs[i+1]}})
	}
	return out
}

// NewKey has it sign with another key from now on.
func (p *Provider) NewKey() {
	p.t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	p.must(err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "idp"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	p.must(err)
	p.key = key
	p.certificate, err = x509.ParseCertificate(der)
	p.must(err)
}

func (p *Provider) must(err error) {
	p.t.Helper()
	if err != nil {
		p.t.Fatal(err)
	}
}

// URL is where its metadata is.
func (p *Provider) URL() string { return p.url + "/metadata" }

// Expires is when its certificate does.
func (p *Provider) Expires() time.Time { return p.certificate.NotAfter }

func (p *Provider) config() *samlidp.Config {
	p.t.Helper()
	c, err := samlidp.New(p.URL(), p.platrium, samlidp.WithSigningKey(p.key, p.certificate), samlidp.WithMetadata(func(md *saml.EntityDescriptor) {
		md.IDPSSODescriptors[0].WantAuthnRequestsSigned = &p.WantsSigned
	}), samlidp.WithIdentityProvider(func(idp *saml.IdentityProvider) {
		idp.ResponseSigning = saml.SignAssertionOnly // as most do
	}))
	p.must(err)
	return c
}

// platrium is what it knows about whoever asks. Without metadata, that is what an
// administrator enters: the entity ID and the address.
func (p *Provider) platrium(_ context.Context, entityID string) (*saml.EntityDescriptor, error) {
	if p.Platrium != nil {
		return samlidp.ParseMetadata(p.Platrium)
	}
	return &saml.EntityDescriptor{EntityID: entityID, SPSSODescriptors: []saml.SPSSODescriptor{{
		AssertionConsumerServices: []saml.IndexedEndpoint{{Binding: saml.HTTPPostBinding, Location: strings.TrimSuffix(entityID, "metadata") + "acs"}},
	}}}, nil
}

// Metadata is what an administrator gives to Platrium.
func (p *Provider) Metadata() []byte {
	p.t.Helper()
	md, err := p.config().MetadataXML()
	p.must(err)
	return md
}

// SignIn is what happens at the provider: a browser arrives at location, the person signs in,
// and the browser is told to send the returned form to the returned address.
func (p *Provider) SignIn(location string) (to string, form url.Values) {
	p.t.Helper()
	c := p.config()
	req, err := c.ParseAuthnRequest(p.t.Context(), httptest.NewRequest(http.MethodGet, location, nil))
	p.must(err)
	return p.respond(c, req)
}

// Unasked is what happens if the person chooses Platrium at the provider.
func (p *Provider) Unasked(entityID, relayState string) (to string, form url.Values) {
	p.t.Helper()
	c := p.config()
	req, err := c.IDPInitiated(p.t.Context(), entityID, relayState)
	p.must(err)
	return p.respond(c, req)
}

func (p *Provider) respond(c *samlidp.Config, req *samlidp.AuthnRequest) (string, url.Values) {
	p.t.Helper()
	person := p.Person
	person.AuthnInstant = time.Now()
	var options []samlidp.ResponseOption
	if p.Change != nil {
		options = append(options, samlidp.WithAssertion(p.Change))
	}
	m, err := c.Response(p.t.Context(), req, person, options...)
	if p.Refuses {
		m, err = c.ErrorResponse(p.t.Context(), req, &saml.StatusError{TopLevel: saml.StatusResponder, SecondLevel: saml.StatusAuthnFailed})
	}
	p.must(err)
	form := url.Values{}
	for k, v := range m.FormValues() {
		form.Set(k, v)
	}
	return m.Destination, form
}

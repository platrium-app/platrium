//go:build ee

package eesaml

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/x/samlsp"

	"platrium/internal/apperr"
)

const (
	// maxMetadata is ample for one provider. Those of whole federations are larger.
	maxMetadata = 1 << 20
	// readAgain is how old metadata gets before a sign-in reads it again. Providers publish a
	// new certificate long before they use it.
	readAgain = time.Hour
)

// Provider is what the metadata of an identity provider says.
type Provider struct {
	EntityID string
	// SignInURL is where people are sent to sign in.
	SignInURL string
	// ExpiresAt is when nobody can sign in any more, unless there is new metadata.
	ExpiresAt time.Time

	metadata     *saml.EntityDescriptor
	certificates [][]byte
	// wantsSigned says that it only answers signed requests.
	wantsSigned bool
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", apperr.ErrInvalid, fmt.Sprintf(format, a...))
}

// readProvider reads metadata and checks that people can sign in with it. How long it is valid
// itself only matters if it isn't fetched again from an address.
func readProvider(metadata []byte, fetched bool) (*Provider, error) {
	if len(metadata) > maxMetadata {
		return nil, invalid("the metadata is larger than 1 MB")
	}
	md, err := samlsp.ParseMetadata(metadata)
	if errors.Is(err, saml.ErrExpired) {
		return nil, invalid("the metadata has expired")
	} else if err != nil {
		log.Printf("saml: metadata: %v", err)
		return nil, invalid("this is not the metadata of one SAML identity provider")
	}

	p := &Provider{EntityID: md.EntityID, metadata: md}
	for _, idp := range md.IDPSSODescriptors {
		for _, s := range idp.SingleSignOnServices {
			if s.Binding == saml.HTTPRedirectBinding && p.SignInURL == "" {
				p.SignInURL = s.Location
			}
		}
		p.wantsSigned = p.wantsSigned || idp.WantAuthnRequestsSigned != nil && *idp.WantAuthnRequestsSigned
		for _, k := range idp.KeyDescriptors {
			if k.Use == "encryption" {
				continue
			}
			for _, c := range k.KeyInfo.X509Data.X509Certificates {
				der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(c.Data), ""))
				if err != nil {
					return nil, invalid("a certificate in the metadata can't be read")
				}
				cert, err := x509.ParseCertificate(der)
				if err != nil {
					return nil, invalid("a certificate in the metadata can't be read")
				}
				p.certificates = append(p.certificates, der)
				if cert.NotAfter.After(p.ExpiresAt) {
					p.ExpiresAt = cert.NotAfter
				}
			}
		}
	}
	if len(p.certificates) == 0 {
		return nil, invalid("the metadata has no certificate to check signatures with")
	}
	if p.SignInURL == "" {
		return nil, invalid("the provider doesn't offer the HTTP-Redirect binding")
	}
	if _, err := secureURL(p.SignInURL); err != nil {
		return nil, invalid("the sign-in address of the provider must use https")
	}
	if until := md.ValidUntil; !fetched && !until.IsZero() && until.Before(p.ExpiresAt) {
		p.ExpiresAt = until
	}
	return p, nil
}

// sameCertificates says whether both trust the same signatures.
func (p *Provider) sameCertificates(as *Provider) bool {
	return bytes.Equal(bytes.Join(p.certificates, nil), bytes.Join(as.certificates, nil))
}

// secureURL checks an address that has to use https. Plain http is for a provider on the same
// machine only.
func secureURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", invalid("%q is not a web address", raw)
	}
	if !secure(u) {
		return "", invalid("the address must use https")
	}
	return raw, nil
}

func secure(u *url.URL) bool {
	h := u.Hostname()
	return u.Scheme == "https" || u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1")
}

// errUnreachable doesn't say why, because whoever chooses the address must not be able to
// find out what the server saw there.
var errUnreachable = invalid("could not read metadata at this address")

// fetch reads metadata from an address that an administrator typed.
func (s *Store) fetch(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errUnreachable
	}
	res, err := s.http.Do(req)
	if err != nil {
		log.Printf("saml: metadata at %s: %v", address, err)
		return nil, errUnreachable
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxMetadata+1))
	if err != nil || res.StatusCode != http.StatusOK || !secure(res.Request.URL) {
		log.Printf("saml: metadata at %s: %s from %s: %v", address, res.Status, res.Request.URL, err)
		return nil, errUnreachable
	}
	return body, nil
}

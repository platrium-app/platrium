//go:build ee

// Package eesaml lets people sign in with an identity provider that speaks SAML 2.0.
package eesaml

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/idpsamlconfig"
	"platrium/internal/safehttp"
	"platrium/internal/secrets"
)

// Store keeps the SAML settings of identity providers.
type Store struct {
	db   *db.DB
	idps *auth.IdpStore
	keys *secrets.Keyring
	http *http.Client
	// base is the public address of the server.
	base string
}

func NewStore(d *db.DB, idps *auth.IdpStore, keys *secrets.Keyring, outbound safehttp.Config, appURL string) *Store {
	return &Store{db: d, idps: idps, keys: keys, http: outbound.Client(10 * time.Second), base: strings.TrimRight(appURL, "/")}
}

// path is where the browser finds what belongs to a provider.
const path = "/api/auth/saml/"

// EntityID is what Platrium calls itself at a provider, and where its own metadata is. It is
// another one for every provider, so none can sign in somebody for another.
func (s *Store) EntityID(idpID string) string { return s.base + path + idpID + "/metadata" }

// ACSURL is where a provider sends people back to.
func (s *Store) ACSURL(idpID string) string { return s.base + path + idpID + "/acs" }

// Mapping says which attributes hold what. Empty means the NameID and the usual names.
type Mapping struct{ Subject, Email, Name string }

func (m *Mapping) normalize() error {
	for _, a := range []*string{&m.Subject, &m.Email, &m.Name} {
		if *a = strings.TrimSpace(*a); len(*a) > 255 {
			return invalid("the name of an attribute is too long")
		}
	}
	return nil
}

// Source is where the metadata of a provider comes from: an address, or else its text.
type Source struct{ URL, XML string }

// Read returns what the metadata says, and the metadata.
func (s *Store) Read(ctx context.Context, from Source) (*Provider, []byte, error) {
	metadata := []byte(strings.TrimSpace(from.XML))
	if from.URL != "" {
		address, err := secureURL(from.URL)
		if err != nil {
			return nil, nil, err
		}
		if metadata, err = s.fetch(ctx, address); err != nil {
			return nil, nil, err
		}
	} else if len(metadata) == 0 {
		return nil, nil, invalid("the metadata of the provider is required")
	}
	p, err := readProvider(metadata, from.URL != "")
	return p, metadata, err
}

// Connection is a provider with its settings.
type Connection struct {
	*auth.IdpProvider
	MetadataURL string
	Mapping     Mapping
	// Provider is nil if the metadata can't be used any more.
	Provider *Provider

	row *ent.IdpSAMLConfig
}

// Get returns a SAML provider, whether it is enabled or not.
func (s *Store) Get(ctx context.Context, idpID string) (*Connection, error) {
	row, err := s.db.IdpSAMLConfig.Query().Where(idpsamlconfig.IdpID(idpID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: SAML identity provider", apperr.ErrNotFound)
	} else if err != nil {
		return nil, fmt.Errorf("failed to read a SAML provider: %w", err)
	}
	idp, err := s.idps.GetInTenant(ctx, row.TenantID, idpID)
	if err != nil {
		return nil, err
	}
	c := &Connection{
		IdpProvider: idp, MetadataURL: row.MetadataURL, row: row,
		Mapping: Mapping{Subject: row.SubjectAttribute, Email: row.EmailAttribute, Name: row.NameAttribute},
	}
	if c.Provider, err = readProvider([]byte(row.Metadata), row.MetadataURL != ""); err != nil {
		log.Printf("saml: idp %s: %v", idpID, err)
	}
	return c, nil
}

// New is a provider that doesn't exist yet.
type New struct {
	// ID is one that NewID returned: the provider has to know its addresses first.
	ID, TenantID, Name string
	auth.ProvisioningPolicy
	Source  Source
	Mapping Mapping
}

func NewID() string { return nanoid.Must() }

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{21}$`)

// Create adds a provider with its settings and a key of its own.
func (s *Store) Create(ctx context.Context, n New) error {
	if _, err := secureURL(s.base); err != nil {
		return invalid("SAML needs a server that people reach over https")
	}
	if !idPattern.MatchString(n.ID) {
		return invalid("this is not an ID for a new provider")
	}
	if err := n.Mapping.normalize(); err != nil {
		return err
	}
	provider, metadata, err := s.Read(ctx, n.Source)
	if err != nil {
		return err
	}
	key, certificate, err := s.newKey(n.ID)
	if err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(tx *ent.Tx) error {
		if _, err := s.idps.CreateTx(ctx, tx, auth.CreateIdpParams{
			ID: n.ID, TenantID: n.TenantID, Type: auth.IdpTypeSAML, Name: n.Name, ProvisioningPolicy: n.ProvisioningPolicy,
			Details: audit.Details{"entity_id": provider.EntityID, "metadata_url": strings.TrimSpace(n.Source.URL)},
		}); err != nil {
			return err
		}
		if err := tx.IdpSAMLConfig.Create().SetTenantID(n.TenantID).SetIdpID(n.ID).SetEntityID(provider.EntityID).
			SetMetadataURL(strings.TrimSpace(n.Source.URL)).SetMetadata(string(metadata)).
			SetSubjectAttribute(n.Mapping.Subject).SetEmailAttribute(n.Mapping.Email).SetNameAttribute(n.Mapping.Name).
			SetPrivateKey(key).SetCertificate(certificate).Exec(ctx); err != nil {
			return fmt.Errorf("failed to save a SAML provider: %w", err)
		}
		return nil
	})
}

// newKey returns a sealed key and its certificate. Providers only compare the certificate,
// so it is good for as long as anybody could want.
func (s *Store) newKey(idpID string) (string, []byte, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", nil, fmt.Errorf("failed to make a key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return "", nil, fmt.Errorf("failed to make a certificate: %w", err)
	}
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "Platrium"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(20, 0, 0),
	}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return "", nil, fmt.Errorf("failed to make a certificate: %w", err)
	}
	sealed, err := s.keys.Seal(base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PrivateKey(key)), idpID)
	return sealed, certificate, err
}

func (s *Store) key(row *ent.IdpSAMLConfig) (*rsa.PrivateKey, *x509.Certificate, error) {
	encoded, err := s.keys.Open(row.PrivateKey, row.IdpID)
	if err != nil {
		return nil, nil, fmt.Errorf("the key of SAML provider %s: %w", row.IdpID, err)
	}
	der, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, nil, fmt.Errorf("the key of SAML provider %s: %w", row.IdpID, err)
	}
	key, err := x509.ParsePKCS1PrivateKey(der)
	if err != nil {
		return nil, nil, fmt.Errorf("the key of SAML provider %s: %w", row.IdpID, err)
	}
	certificate, err := x509.ParseCertificate(row.Certificate)
	return key, certificate, err
}

// Update changes the settings of a provider. Without a source, the metadata stays.
func (s *Store) Update(ctx context.Context, tenantID, idpID string, from *Source, m Mapping) error {
	if err := m.normalize(); err != nil {
		return err
	}
	c, err := s.Get(ctx, idpID)
	if err != nil {
		return err
	}
	if c.TenantID != tenantID {
		return fmt.Errorf("%w: SAML identity provider", apperr.ErrNotFound)
	}
	details := audit.Details{}
	details.Change("subject_attribute", c.Mapping.Subject, m.Subject)
	details.Change("email_attribute", c.Mapping.Email, m.Email)
	details.Change("name_attribute", c.Mapping.Name, m.Name)
	c.Mapping = m
	if from == nil {
		return s.save(ctx, c, nil, audit.Event{Details: details})
	}
	provider, metadata, err := s.Read(ctx, *from)
	if err != nil {
		return err
	}
	address := strings.TrimSpace(from.URL)
	details.Change("metadata_url", c.MetadataURL, address)
	c.MetadataURL = address
	if err := c.replace(provider, details); err != nil {
		return err
	}
	return s.save(ctx, c, metadata, audit.Event{Details: details})
}

// replace takes what new metadata says. It has to be about the same provider, because people
// are known by what that one calls them.
func (c *Connection) replace(p *Provider, details audit.Details) error {
	if p.EntityID != c.row.EntityID {
		return invalid("this metadata is of another provider (%s, not %s). Add a new one instead", p.EntityID, c.row.EntityID)
	}
	if c.Provider == nil || !c.Provider.sameCertificates(p) {
		details["certificates"] = "changed"
	}
	c.Provider = p
	return nil
}

// save writes the settings, and the metadata unless it is nil.
func (s *Store) save(ctx context.Context, c *Connection, metadata []byte, e audit.Event) error {
	return s.db.WithTx(ctx, func(tx *ent.Tx) error {
		update := tx.IdpSAMLConfig.UpdateOne(c.row).SetMetadataURL(c.MetadataURL).
			SetSubjectAttribute(c.Mapping.Subject).SetEmailAttribute(c.Mapping.Email).SetNameAttribute(c.Mapping.Name)
		if metadata != nil {
			update.SetMetadata(string(metadata)).SetMetadataReadAt(time.Now().UTC())
		}
		if err := update.Exec(ctx); err != nil {
			return fmt.Errorf("failed to save a SAML provider: %w", err)
		}
		if len(e.Details) > 0 {
			e.Action, e.TenantID, e.Item = audit.IdpChanged, c.TenantID, c.Party()
			audit.InTx(ctx, tx, e)
		}
		return nil
	})
}

// refresh reads the metadata again if it is old, which is how new certificates arrive. One
// sign-in does that for all. If it doesn't work, the old metadata stays for another while.
func (s *Store) refresh(ctx context.Context, c *Connection) {
	if c.MetadataURL == "" {
		return
	}
	if c.Provider != nil {
		if time.Since(c.row.MetadataReadAt) < readAgain {
			return
		}
		n, err := s.db.IdpSAMLConfig.Update().Where(idpsamlconfig.ID(c.row.ID), idpsamlconfig.MetadataReadAtLT(time.Now().UTC().Add(-readAgain))).
			SetMetadataReadAt(time.Now().UTC()).Save(ctx)
		if err != nil || n == 0 {
			return
		}
	}
	provider, metadata, err := s.Read(ctx, Source{URL: c.MetadataURL})
	details := audit.Details{}
	if err == nil {
		err = c.replace(provider, details)
	}
	if err == nil {
		err = s.save(ctx, c, metadata, audit.Event{Actor: audit.System, Details: details})
	}
	if err != nil {
		log.Printf("saml: idp %s: failed to read the metadata again: %v", c.ID, err)
	}
}

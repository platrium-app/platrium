//go:build ee

package eegraphql

import eesaml "platrium/internal/ee/saml"

func samlSource(in SamlMetadataInput) eesaml.Source {
	if in.URL != nil {
		return eesaml.Source{URL: *in.URL}
	}
	if in.XML != nil {
		return eesaml.Source{XML: *in.XML}
	}
	return eesaml.Source{}
}

func (r *Resolver) samlServiceProvider(id string) *SamlServiceProvider {
	return &SamlServiceProvider{ID: id, EntityID: r.SamlAdmin.EntityID(id), AcsURL: r.SamlAdmin.ACSURL(id)}
}

func mapSamlMetadata(p *eesaml.Provider) *SamlMetadata {
	if p == nil {
		return nil
	}
	return &SamlMetadata{EntityID: p.EntityID, SignInURL: p.SignInURL, ExpiresAt: p.ExpiresAt}
}

func (r *Resolver) mapSamlConnection(c *eesaml.Connection) *SamlConnection {
	out := &SamlConnection{ServiceProvider: r.samlServiceProvider(c.ID), Metadata: mapSamlMetadata(c.Provider), Attributes: &SamlAttributes{Subject: c.Mapping.Subject, Email: c.Mapping.Email, Name: c.Mapping.Name}}
	if c.MetadataURL != "" {
		out.MetadataURL = &c.MetadataURL
	}
	return out
}

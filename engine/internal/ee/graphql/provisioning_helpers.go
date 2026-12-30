//go:build ee

package eegraphql

import eescim "platrium/internal/ee/scim"

func mapProvisioningProvider(c *eescim.Connection) *ProvisioningProvider {
	out := &ProvisioningProvider{ID: c.ID, Name: c.Name, Enabled: c.On, LastUsedAt: c.LastUsedAt, UserCount: c.Users, GroupCount: c.Groups}
	if c.On {
		out.TokenPrefix, out.TokenCreatedAt = &c.TokenPrefix, &c.TokenCreatedAt
	}
	return out
}

//go:build ee

package eegraphql

import (
	"platrium/internal/ee/auditlog"
	core "platrium/internal/graphql"
)

func mapAuditTypes(types []auditlog.Type) []*AuditDestinationType {
	out := make([]*AuditDestinationType, len(types))
	for i, t := range types {
		out[i] = &AuditDestinationType{ID: t.Name, Name: t.Label, Description: t.Description, Fields: core.MapFormFields(t.Fields)}
	}
	return out
}

func mapAuditDestination(d *auditlog.Destination, err error) (*AuditDestination, error) {
	if d == nil || err != nil {
		return nil, err
	}
	out := &AuditDestination{
		Type: d.Type, Settings: core.MapFormValues(d.Settings), SecretsSet: d.SecretsSet, Enabled: d.Enabled,
		LastSuccessAt: d.LastSuccessAt, FailingSince: d.FailingSince, Dropped: d.Dropped, DroppedFrom: d.DroppedFrom, DroppedTo: d.DroppedTo,
	}
	if d.Problem != "" {
		out.Problem = &d.Problem
	}
	return out, nil
}

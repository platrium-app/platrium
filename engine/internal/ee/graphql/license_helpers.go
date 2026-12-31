//go:build ee

package eegraphql

import (
	"strings"

	"platrium/internal/ee/licensing"
)

func mapLicense(s *licensing.Status, err error) (*License, error) {
	if err != nil {
		return nil, err
	}
	out := &License{State: s.State, Users: s.Users, OverLimitSince: s.OverLimitSince, LocksAt: s.LocksAt, InstallationID: s.Installation}
	if s.Problem != "" {
		out.Problem = &s.Problem
	}
	if l := s.License; l != nil {
		out.Terms = &LicenseTerms{
			ID: l.ID, Customer: l.Customer, Plan: l.Plan, Trial: l.Trial, MaxUsers: l.Users,
			IssuedAt: l.IssuedAt, PaidUntil: l.PaidUntil, EndsAt: l.EndsAt,
		}
		if billing := LicenseBilling(strings.ToUpper(string(l.Billing))); billing.IsValid() {
			out.Terms.Billing = &billing
		}
	}
	return out, nil
}

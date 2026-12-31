// Package licensingtest issues licenses for tests. Whatever imports it trusts them.
package licensingtest

import (
	"crypto/ed25519"
	"testing"
	"time"

	"platrium/internal/ee/licensing"
	"platrium/internal/ee/licensing/licensekey"
	"platrium/internal/infra/db"
	"platrium/internal/secrets"
)

var issuing, issuer = trusted()

func trusted() (ed25519.PrivateKey, string) {
	rootKey, root, err := ed25519.GenerateKey(nil)
	if err != nil {
		panic(err)
	}
	key, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		panic(err)
	}
	issuer, err := licensekey.Certify(licensekey.Issuer{Key: key, Root: "test", EndsAt: time.Now().AddDate(10, 0, 0)}, root)
	if err != nil {
		panic(err)
	}
	licensing.Roots["test"] = rootKey
	return private, issuer
}

// Issue returns a license for what an installation requested. Without a change, it is
// unlimited and lasts a year.
func Issue(t testing.TB, request string, change func(*licensekey.License)) string {
	t.Helper()
	r, err := licensekey.ReadRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	l := licensekey.License{
		ID: "lic_test", Installation: r.Installation, InstallationKey: r.InstallationKey, Customer: "Example Inc.", Plan: "enterprise",
		Billing: licensekey.Unlimited, IssuedAt: now, PaidUntil: now.AddDate(1, 0, 0), EndsAt: now.AddDate(1, 0, 14),
	}
	if change != nil {
		change(&l)
	}
	text, err := licensekey.Issue(l, issuer, issuing)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// Licensed returns the license of an installation that may use everything.
func Licensed(t testing.TB, d *db.DB) *licensing.License {
	t.Helper()
	l := licensing.New(d, secrets.New("a key for licenses"), "test")
	request, err := l.Request(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Install(t.Context(), Issue(t, request, nil)); err != nil {
		t.Fatal(err)
	}
	return l
}

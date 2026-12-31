package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"platrium/internal/ee/licensing"
	"platrium/internal/ee/licensing/licensekey"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/secrets"
)

// From a new root key to a license that a server takes.
func TestIssuesALicense(t *testing.T) {
	folder, now := t.TempDir(), time.Now().UTC().Truncate(time.Second)
	root, issuer := filepath.Join(folder, "root.pem"), filepath.Join(folder, "issuer.json")
	do := func(in, command string, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(command, args, strings.NewReader(in), &out, now); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		return out.String()
	}
	line := do("", "root", "-out", root, "-name", "cli")
	key := regexp.MustCompile(`"cli": publicKey\("(.+)"\),`).FindStringSubmatch(line)
	if key == nil {
		t.Fatalf("it printed %s", line)
	}
	public, err := base64.StdEncoding.DecodeString(key[1])
	if err != nil {
		t.Fatal(err)
	}
	licensing.Roots["cli"] = public
	do("", "issuer", "-root", root, "-name", "cli", "-out", issuer)
	for _, file := range []string{root, issuer} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", file, info.Mode(), err)
		}
	}

	server := licensing.New(dbtest.New(t), secrets.New("k"), "installation")
	request, err := server.Request(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args []string
		want func(*licensekey.License) bool
	}{
		"unlimited": {nil, func(l *licensekey.License) bool {
			return l.Billing == licensekey.Unlimited && l.Users == nil && l.EndsAt.Equal(now.AddDate(0, 0, 395))
		}},
		"fixed":   {[]string{"-users", "50", "-days", "30", "-extra", "14"}, func(l *licensekey.License) bool { return *l.Users == 50 && l.EndsAt.Equal(now.AddDate(0, 0, 44)) }},
		"growing": {[]string{"-growing"}, func(l *licensekey.License) bool { return l.Billing == licensekey.Growing }},
		"trial":   {[]string{"-trial"}, func(l *licensekey.License) bool { return l.Trial && l.EndsAt.Equal(now.AddDate(0, 0, 30)) }},
	} {
		text := do(request, "issue", append([]string{"-issuer", issuer, "-customer", "Example Inc."}, c.args...)...)
		if err := server.Install(t.Context(), text); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s, err := server.Status(t.Context()); err != nil || !s.Allows() || !c.want(s.License) {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
		if got := do(text, "read"); !strings.Contains(got, `"customer": "Example Inc."`) {
			t.Errorf("%s reads as %s", name, got)
		}
	}

	for name, args := range map[string][]string{
		"overwrites a root key": {"root", "-out", root, "-name", "cli"},
		"takes both kinds":      {"issue", "-issuer", issuer, "-customer", "x", "-users", "5", "-growing"},
		"needs no customer":     {"issue", "-issuer", issuer},
		"knows any command":     {"sell"},
	} {
		if err := run(args[0], args[1:], strings.NewReader(request), &bytes.Buffer{}, now); err == nil {
			t.Errorf("it %s", name)
		}
	}
}

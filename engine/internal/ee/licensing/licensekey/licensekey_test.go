package licensekey

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"
)

type keys struct {
	root, issuing ed25519.PrivateKey
	issuer        string
	roots         Roots
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func public(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

var end = time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)

func newKeys(t *testing.T) *keys {
	t.Helper()
	k := &keys{root: newKey(t), issuing: newKey(t)}
	k.roots = Roots{"one": public(k.root)}
	k.issuer = must(Certify(Issuer{Key: public(k.issuing), Root: "one", EndsAt: end}, k.root))
	return k
}

func must(text string, err error) string {
	if err != nil {
		panic(err)
	}
	return text
}

func TestReadsWhatWasIssued(t *testing.T) {
	k, users := newKeys(t), 50
	text := must(Issue(License{ID: "lic_1", Customer: "Example Inc.", Billing: Fixed, Users: &users, EndsAt: end}, k.issuer, k.issuing))
	if !strings.HasPrefix(text, "platrium_license_v1.") || strings.Count(text, ".") != 4 {
		t.Errorf("it looks like %s", text)
	}
	// As an email might break it.
	l, err := Read(" "+text[:70]+"\r\n"+text[70:]+"\n", k.roots)
	if err != nil {
		t.Fatal(err)
	}
	if l.ID != "lic_1" || l.Customer != "Example Inc." || *l.Users != 50 || !l.EndsAt.Equal(end) {
		t.Errorf("it says %+v", l)
	}
}

func TestRefusesWhatNobodyVouchesFor(t *testing.T) {
	k, stranger := newKeys(t), newKeys(t)
	good := must(Issue(License{Billing: Unlimited, EndsAt: end}, k.issuer, k.issuing))
	other := must(Issue(License{Billing: Unlimited, Customer: "x", EndsAt: end}, k.issuer, k.issuing))
	g, o := strings.Split(good, "."), strings.Split(other, ".")
	// It says that it is by the root that everybody trusts.
	byStranger := must(Issue(License{Billing: Unlimited, EndsAt: end}, stranger.issuer, stranger.issuing))
	unknown := must(Certify(Issuer{Key: public(k.issuing), Root: "two", EndsAt: end}, k.root))
	tooLong := must(sign(licensePrefix, License{Billing: Unlimited, EndsAt: end.Add(time.Second)}, k.issuing)) + "." + strings.TrimPrefix(k.issuer, issuerPrefix)
	// The root signs issuers. What it signs can't be read as a license by itself.
	for name, c := range map[string]struct {
		text string
		want error
	}{
		"nothing":                      {"", ErrMalformed},
		"half of it":                   {good[:len(good)/2], ErrMalformed},
		"another kind":                 {strings.Replace(good, "license", "request", 1), ErrMalformed},
		"the content of another":       {strings.Join([]string{g[0], o[1], g[2], g[3], g[4]}, "."), ErrUntrusted},
		"the issuer of a stranger":     {byStranger, ErrUntrusted},
		"a root that nobody knows":     {must(Issue(License{Billing: Unlimited, EndsAt: end}, unknown, k.issuing)), ErrUntrusted},
		"longer than the issuer lasts": {tooLong, ErrUntrusted},
	} {
		if _, err := Read(c.text, k.roots); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, not %v", name, err, c.want)
		}
	}
	if _, err := Read(good, nil); !errors.Is(err, ErrUntrusted) {
		t.Errorf("without any root key: %v", err)
	}
}

// Licenses of later versions have more fields.
func TestTakesFieldsItDoesNotKnow(t *testing.T) {
	k := newKeys(t)
	issue := func(critical ...string) string {
		content := map[string]any{"id": "lic_1", "billing": "by_the_moon", "regions": []string{"eu"}, "ends_at": end, "critical": critical}
		return must(sign(licensePrefix, content, k.issuing)) + "." + strings.TrimPrefix(k.issuer, issuerPrefix)
	}
	if l, err := Read(issue("ends_at"), k.roots); err != nil || l.ID != "lic_1" {
		t.Errorf("%+v, %v", l, err)
	}
	if _, err := Read(issue("ends_at", "regions"), k.roots); !errors.Is(err, ErrTooNew) {
		t.Errorf("a field that it has to know: %v", err)
	}
}

func TestIssuesNothingUseless(t *testing.T) {
	k, users := newKeys(t), 5
	for name, l := range map[string]License{
		"after its issuer":         {Billing: Unlimited, EndsAt: end.Add(time.Hour)},
		"fixed without a number":   {Billing: Fixed, EndsAt: end},
		"unlimited, with a number": {Billing: Unlimited, Users: &users, EndsAt: end},
	} {
		if _, err := Issue(l, k.issuer, k.issuing); err == nil {
			t.Errorf("it issued one %s", name)
		}
	}
	if _, err := Issue(License{Billing: Unlimited, EndsAt: end}, k.issuer, newKey(t)); err == nil {
		t.Error("it issued one with a key that isn't the issuer's")
	}
}

func TestRequest(t *testing.T) {
	key := newKey(t)
	text := must(NewRequest("abc", key))
	if r, err := ReadRequest(text + "\n"); err != nil || r.Installation != "abc" || !r.InstallationKey.Equal(public(key)) {
		t.Errorf("%+v, %v", r, err)
	}
	if _, err := ReadRequest(text[:len(text)-3]); err == nil {
		t.Error("it took a part of one")
	}
}

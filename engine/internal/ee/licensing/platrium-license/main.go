// Command platrium-license makes the keys that licenses are signed with, and licenses by
// hand. It never runs on a customer's server.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"platrium/internal/ee/licensing"
	"platrium/internal/ee/licensing/licensekey"
)

const usage = `platrium-license makes licenses for the Enterprise Edition.

  root   -out root.pem -name root-1        makes a root key, and prints its public half for roots.go
  issuer -root root.pem -name root-1 -out issuer.json
                                           makes a key that may sign licenses for two years
  issue  -issuer issuer.json -customer "Example Inc." [-users 50 | -growing] [-trial] [-days 365] [-extra 30] < request.txt
                                           prints a license. Without -users and -growing it is unlimited
  read   < license.txt                     prints what is in a license, if a root key in roots.go vouches for it

Keep root keys offline. No file is ever overwritten.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:], os.Stdin, os.Stdout, time.Now().UTC().Truncate(time.Second)); err != nil {
		fmt.Fprintln(os.Stderr, "platrium-license:", err)
		os.Exit(1)
	}
}

func run(command string, args []string, in io.Reader, out io.Writer, now time.Time) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	switch command {
	case "root":
		file, name := flags.String("out", "", "the new file"), flags.String("name", "", "its name in roots.go")
		if err := parse(flags, args, "out", "name"); err != nil {
			return err
		}
		return makeRoot(*file, *name, out)
	case "issuer":
		root, name := flags.String("root", "", "the file of the root key"), flags.String("name", "", "its name in roots.go")
		file, days := flags.String("out", "", "the new file"), flags.Int("days", 2*365, "how long it may sign")
		if err := parse(flags, args, "root", "name", "out"); err != nil {
			return err
		}
		return makeIssuer(*root, *name, *file, now.AddDate(0, 0, *days))
	case "issue":
		file, customer := flags.String("issuer", "", "the file of the issuer"), flags.String("customer", "", "who it is for")
		users, growing := flags.Int("users", 0, "how many users there may be"), flags.Bool("growing", false, "any number of users, which is billed")
		trial, days := flags.Bool("trial", false, "a trial, which has no extra days"), flags.Int("days", 0, "how long it is paid for. 365, or 30 for a trial")
		extra := flags.Int("extra", 30, "how many days it works after that")
		if err := parse(flags, args, "issuer", "customer"); err != nil {
			return err
		}
		l := licensekey.License{ID: "lic_" + rand.Text(), Customer: *customer, Plan: "enterprise", Trial: *trial, Billing: licensekey.Unlimited, IssuedAt: now}
		switch {
		case *users < 0 || *days < 0 || *extra < 0:
			return errors.New("numbers can't be negative")
		case *users > 0 && *growing:
			return errors.New("use -users or -growing, not both")
		case *users > 0:
			l.Billing, l.Users = licensekey.Fixed, users
		case *growing:
			l.Billing = licensekey.Growing
		}
		if *trial {
			*extra = 0
		}
		if *days == 0 {
			if *days = 365; *trial {
				*days = 30
			}
		}
		l.PaidUntil = now.AddDate(0, 0, *days)
		l.EndsAt = l.PaidUntil.AddDate(0, 0, *extra)
		return issue(*file, l, in, out)
	case "read":
		text, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		l, err := licensekey.Read(string(text), licensing.Roots)
		if err != nil {
			return err
		}
		pretty := json.NewEncoder(out)
		pretty.SetIndent("", "  ")
		return pretty.Encode(l)
	}
	return fmt.Errorf("there is no command %q", command)
}

// parse reads the flags, of which some have to be there.
func parse(flags *flag.FlagSet, args []string, needed ...string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	for _, name := range needed {
		if flags.Lookup(name).Value.String() == "" {
			return fmt.Errorf("-%s is missing", name)
		}
	}
	return nil
}

func makeRoot(file, name string, out io.Writer) error {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return err
	}
	if err := save(file, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "\t%q: publicKey(%q),\n", name, base64.StdEncoding.EncodeToString(public))
	return err
}

// issuer is the file that the license server signs with.
type issuer struct {
	// Issuer is what licensekey.Certify returned.
	Issuer string `json:"issuer"`
	// PrivateKey is in PKCS #8.
	PrivateKey []byte `json:"private_key"`
}

func makeIssuer(rootFile, name, file string, endsAt time.Time) error {
	raw, err := os.ReadFile(rootFile)
	if err != nil {
		return err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return fmt.Errorf("%s isn't a root key", rootFile)
	}
	root, err := privateKey(block.Bytes)
	if err != nil {
		return err
	}
	if trusted, known := licensing.Roots[name]; known && !trusted.Equal(root.Public()) {
		return fmt.Errorf("%s isn't the root key that roots.go calls %q", rootFile, name)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	var i issuer
	if i.Issuer, err = licensekey.Certify(licensekey.Issuer{Key: public, Root: name, EndsAt: endsAt}, root); err != nil {
		return err
	}
	if i.PrivateKey, err = x509.MarshalPKCS8PrivateKey(private); err != nil {
		return err
	}
	content, err := json.MarshalIndent(i, "", "  ")
	if err != nil {
		return err
	}
	return save(file, append(content, '\n'))
}

func issue(file string, l licensekey.License, in io.Reader, out io.Writer) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var i issuer
	if err := json.Unmarshal(raw, &i); err != nil {
		return fmt.Errorf("%s isn't an issuer: %w", file, err)
	}
	key, err := privateKey(i.PrivateKey)
	if err != nil {
		return err
	}
	text, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	request, err := licensekey.ReadRequest(string(text))
	if err != nil {
		return err
	}
	l.Installation, l.InstallationKey = request.Installation, request.InstallationKey
	license, err := licensekey.Issue(l, i.Issuer, key)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, license)
	return err
}

func privateKey(der []byte) (ed25519.PrivateKey, error) {
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("the private key can't be read: %w", err)
	}
	private, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("the private key isn't an Ed25519 key")
	}
	return private, nil
}

// save writes a new file that only its owner can read.
func save(name string, content []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	return errors.Join(err, f.Close())
}

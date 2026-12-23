package setup

import (
	"context"
	"errors"
	"log"

	"platrium/internal/cluster"
)

// Config is the configuration of the setup.
type Config struct {
	TestAccount bool `env:"DANGEROUS_ENABLE_TESTACCOUNT" envDefault:"false" help:"Development only. true skips the setup page of a new server and creates the administrator testing@platrium.org with the password 12345678, which everybody knows."`
}

// testAccount is what DANGEROUS_ENABLE_TESTACCOUNT sets a new server up with.
var testAccount = Params{
	OrganizationName: "Testing Tenant",
	AdminName:        "Testing Admin",
	AdminEmail:       "testing@platrium.org",
	AdminPassword:    "12345678",
}

// CompleteWithTestAccount finishes the setup of a new server with the test
// account. A server that is set up already stays as it is.
func (s *Service) CompleteWithTestAccount(ctx context.Context) error {
	err := s.Complete(ctx, testAccount)
	if errors.Is(err, cluster.ErrReady) {
		log.Println("setup: WARNING: DANGEROUS_ENABLE_TESTACCOUNT is on. This server was set up before, so nothing was created, but a test account from an earlier start still works")
		return nil
	}
	if err != nil {
		return err
	}
	log.Printf("setup: WARNING: DANGEROUS_ENABLE_TESTACCOUNT is on. Anyone who can reach this server can sign in as %s, whose password is public", testAccount.AdminEmail)
	return nil
}
